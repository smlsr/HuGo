//go:build ignore

// Command gen reads the Role x Object x Action matrix tables in
// docs/spec/AUTH-TENANCY.md and generates internal/authz/matrix/matrix_gen_test.go.
//
// Invoked via `go generate ./internal/authz/matrix/...`.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hugo-ai/hugo/internal/authz/matrix"
)

func main() {
	specPath := flag.String("spec", filepath.Join("..", "..", "..", "docs", "spec", "AUTH-TENANCY.md"), "path to docs/spec/AUTH-TENANCY.md")
	outPath := flag.String("out", "matrix_gen_test.go", "output path for generated Go test file")
	flag.Parse()

	if err := run(*specPath, *outPath); err != nil {
		fmt.Fprintf(os.Stderr, "authz/matrix gen: %v\n", err)
		os.Exit(1)
	}
}

func run(specPath, outPath string) error {
	m, err := matrix.ParseSpecFile(specPath)
	if err != nil {
		return err
	}
	src, err := matrix.GenerateTestSource(m)
	if err != nil {
		return err
	}
	return writeFileAtomic(outPath, src, 0o644)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output dir %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".matrix_gen_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %q: %w", path, err)
	}
	keepTmp = true
	return nil
}
