//go:build integration

package release

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The real web build, on a clean clone of this repository's HEAD as
// self-update makes one: it must leave an index.html, keep the clone clean,
// and give a binary that says it carries the UI. Needs Node and npm.
func TestNPMBuildsThisRepositorysUI(t *testing.T) {
	web := NPM{Env: os.Environ()}
	if err := web.Ready(); err != nil {
		t.Skipf("not run: %v", err)
	}
	root := gitT(t, mustAbs(t, "."), "rev-parse", "--show-toplevel")
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	gitT(t, tmp, "clone", "-q", root, src)

	u := &Updater{cfg: UpdaterConfig{Web: web}}
	if err := u.buildWeb(context.Background(), src); err != nil {
		t.Fatalf("buildWeb: %v", err)
	}
	if got := gitT(t, src, "status", "--porcelain"); got != "" {
		t.Errorf("the web build made the clone dirty:\n%s", got)
	}
	bin := filepath.Join(tmp, "afm")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/afm")
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.CommandContext(t.Context(), bin, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("afm version: %v\n%s", err, out)
	}
	t.Logf("afm version:\n%s", out)
	first, _, _ := strings.Cut(string(out), "\n")
	if err := checkVersion(context.Background(), bin, strings.TrimPrefix(first, "afm "), true); err != nil {
		t.Error(err)
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
