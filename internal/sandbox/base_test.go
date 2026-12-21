package sandbox

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// masterFixture is the operator's clone of a bare origin whose default
// branch is master, with a dev branch too.
func masterFixture(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	origin, operator := filepath.Join(base, "origin.git"), filepath.Join(base, "operator")
	git(t, base, "init", "-q", "--bare", "-b", "master", origin)
	git(t, base, "clone", "-q", origin, operator)
	setIdentity(t, operator)
	writeFile(t, operator, "README.md", "hello\n")
	git(t, operator, "add", "README.md")
	git(t, operator, "commit", "-q", "-m", "initial")
	git(t, operator, "push", "-q", "origin", "master")
	git(t, operator, "push", "-q", "origin", "master:dev")
	// A clone of a repo with commits records origin/HEAD; this one was
	// cloned empty, so it is set as such a clone would have it.
	git(t, operator, "remote", "set-head", "origin", "master")
	return operator
}

func TestResolveBase(t *testing.T) {
	operator := masterFixture(t)
	tests := []struct{ name, base, want string }{
		{name: "no base takes the remote's default branch", base: "", want: "master"},
		{name: "a given base that exists is kept", base: "dev", want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveBase(t.Context(), operator, "origin", tt.base)
			if err != nil || got != tt.want {
				t.Fatalf("base = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestResolveBaseNamesTheBranchesForAMissingOne(t *testing.T) {
	_, err := ResolveBase(t.Context(), masterFixture(t), "origin", "main")
	if !errors.Is(err, ErrNoBase) {
		t.Fatalf("err = %v, want ErrNoBase", err)
	}
	for _, w := range []string{`no branch "main" on origin`, "master", "dev"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err %q does not name %q", err, w)
		}
	}
}

// A remote that cannot be reached falls back to the clone's own record of
// the remote's default branch.
func TestResolveBaseFallsBackToOriginHEAD(t *testing.T) {
	operator := masterFixture(t)
	git(t, operator, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	got, err := ResolveBase(t.Context(), operator, "origin", "")
	if err != nil {
		t.Fatalf("ResolveBase: %v", err)
	}
	if got != "master" {
		t.Errorf("base = %q, want master", got)
	}
}

func TestResolveBaseNoDefault(t *testing.T) {
	operator := masterFixture(t)
	git(t, operator, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	git(t, operator, "remote", "set-head", "origin", "-d")
	_, err := ResolveBase(t.Context(), operator, "origin", "")
	if !errors.Is(err, ErrNoBase) || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("err = %v, want ErrNoBase asking for --base", err)
	}
}
