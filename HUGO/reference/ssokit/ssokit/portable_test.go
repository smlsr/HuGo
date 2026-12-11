package sso_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowed are the only third-party imports of the kit.
var allowed = []string{"github.com/coreos/go-oidc/v3/", "golang.org/x/oauth2"}

// Test_kit_imports_only_stdlib_go_oidc_oauth2_and_itself keeps the kit portable: no import of the
// host application, of an ORM or of any other module. testdata/ is skipped.
func Test_kit_imports_only_stdlib_go_oidc_oauth2_and_itself(t *testing.T) {
	self := kitImportPath(t)
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			ip, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(ip, "/")
			if !strings.Contains(first, ".") || ip == self || strings.HasPrefix(ip, self+"/") || hasAllowedPrefix(ip) {
				continue
			}
			t.Errorf("%s imports %s: the kit may import only the standard library, %v and itself", p, ip, allowed)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func hasAllowedPrefix(ip string) bool {
	for _, a := range allowed {
		if strings.HasPrefix(ip, a) {
			return true
		}
	}
	return false
}

// kitImportPath is the import path of this directory: the module path of the nearest go.mod plus
// the directory's path below it.
func kitImportPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for root := dir; ; root = filepath.Dir(root) {
		b, err := os.ReadFile(filepath.Join(root, "go.mod"))
		if err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if mod, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
					rel, err := filepath.Rel(root, dir)
					if err != nil {
						t.Fatal(err)
					}
					return path.Join(strings.TrimSpace(mod), filepath.ToSlash(rel))
				}
			}
			t.Fatalf("%s/go.mod names no module", root)
		}
		if filepath.Dir(root) == root {
			t.Fatal("no go.mod above the kit")
		}
	}
}
