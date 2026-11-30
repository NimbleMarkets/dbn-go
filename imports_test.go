// Copyright (c) 2026 Neomantra Corp

//go:build !js

package dbn_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// isHeavy reports whether dep is a package the root package must not pull
// in, so that a program that only reads DBN (a WebAssembly page, say) stays
// small: no networking or HTTP, no subprocesses, no terminal UI, no Arrow or
// Parquet, no CLI framework.
func isHeavy(dep string) bool {
	switch dep {
	case "net", "os/exec":
		return true
	}
	for _, prefix := range []string{
		"net/http",
		"github.com/apache/arrow",
		"github.com/charmbracelet/",
		"github.com/spf13/",
		"golang.org/x/term",
		"golang.org/x/sys",
	} {
		if strings.HasPrefix(dep, prefix) {
			return true
		}
	}
	return strings.Contains(dep, "parquet")
}

// heavyDeps lists the heavy packages pkg depends on when built for goos/goarch.
func heavyDeps(t *testing.T, pkg, goos, goarch string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", pkg)
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps %s (%s/%s): %v", pkg, goos, goarch, err)
	}
	var found []string
	for dep := range strings.Lines(string(out)) {
		if dep = strings.TrimSpace(dep); isHeavy(dep) {
			found = append(found, dep)
		}
	}
	return found
}

func TestRootPackageHasNoHeavyImports(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool is not on PATH")
	}
	for _, target := range [][2]string{{"js", "wasm"}, {"linux", "amd64"}, {"windows", "amd64"}} {
		if found := heavyDeps(t, ".", target[0], target[1]); len(found) > 0 {
			t.Errorf("on %s/%s the root package pulls in %v", target[0], target[1], found)
		}
	}

	// The check must be able to fail: these packages are known to use what
	// it looks for.
	for pkg, want := range map[string]string{
		"./hist":           "net/http",
		"./internal/file":  "parquet",
		"./cmd/dbn-go-tui": "github.com/charmbracelet/",
	} {
		found := strings.Join(heavyDeps(t, pkg, "linux", "amd64"), " ")
		if !strings.Contains(found, want) {
			t.Errorf("the check found no %q under %s; it found %q", want, pkg, found)
		}
	}
}
