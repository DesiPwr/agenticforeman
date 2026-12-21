package release

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// script writes an executable shell script at dir/name.
func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	write(t, dir, name, "#!/bin/sh\n"+body)
	path := filepath.Join(dir, name)
	if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // G302: a test script must run
		t.Fatal(err)
	}
	return path
}

func TestNPMReady(t *testing.T) {
	dir := t.TempDir()
	node := script(t, dir, "node", "")
	npm := script(t, dir, "npm", "")
	none := filepath.Join(dir, "none")
	tests := map[string]struct {
		node, npm string
		missing   string
	}{
		"both":    {node: node, npm: npm},
		"no node": {node: none, npm: npm, missing: "node"},
		"no npm":  {node: node, npm: none, missing: "npm"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := NPM{Node: tt.node, NPM: tt.npm}.Ready()
			if tt.missing == "" {
				if err != nil {
					t.Errorf("Ready = %v", err)
				}
				return
			}
			if !errors.Is(err, ErrWebToolsMissing) || !strings.Contains(err.Error(), tt.missing) {
				t.Errorf("Ready = %v, want ErrWebToolsMissing naming %s", err, tt.missing)
			}
		})
	}
}

// Build runs npm ci then npm run build in the clone's web directory, as make
// web does.
func TestNPMBuild(t *testing.T) {
	bin := t.TempDir()
	src := t.TempDir()
	write(t, src, "web/package.json", "{}")
	log := filepath.Join(bin, "log")
	npm := script(t, bin, "npm", "echo \"$(pwd -P) $*\" >> '"+log+"'\n")

	if err := (NPM{NPM: npm, Env: os.Environ()}).Build(context.Background(), src); err != nil {
		t.Fatalf("Build: %v", err)
	}
	b, err := os.ReadFile(log) //nolint:gosec // G304: the test's own log
	if err != nil {
		t.Fatal(err)
	}
	web, err := filepath.EvalSymlinks(filepath.Join(src, "web"))
	if err != nil {
		t.Fatal(err)
	}
	want := web + " ci\n" + web + " run build\n"
	if got := string(b); got != want {
		t.Errorf("npm calls = %q, want %q", got, want)
	}

	failing := script(t, bin, "npm-fails", "echo boom >&2\nexit 1\n")
	if err := (NPM{NPM: failing}).Build(context.Background(), src); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Build with a failing npm = %v, want its output", err)
	}
}
