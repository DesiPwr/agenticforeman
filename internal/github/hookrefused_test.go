package github

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// findingsHook installs a pre-push hook in clone that prints noise in
// colour, then refuses the push with probe findings until the
// branch holds fixed.txt.
func findingsHook(t *testing.T, clone string) {
	t.Helper()
	hook := "#!/bin/sh\n" +
		"[ -f fixed.txt ] && exit 0\n" +
		"i=0\nwhile [ $i -lt 200 ]; do printf '\\033[1;34mINFO\\033[0m scanning file %d of 200\\r\\n' $i; i=$((i+1)); done\n" +
		"printf '\\033[31mprobe: 2 new/aggravated error(s)\\033[0m\\n' >&2\n" +
		"printf '  src/table.tsx:40 Refactor this function to reduce its Cognitive Complexity from 22 to the 15 allowed.\\n' >&2\n" +
		"printf '  src/form.tsx:12 Refactor this function to reduce its Cognitive Complexity from 18 to the 15 allowed.\\n' >&2\n" +
		"printf 'pre-push: blocked\\n' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(clone, ".git", "hooks", "pre-push"), []byte(hook), 0o700); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
}

// A repo's pre-push hook refused the push
// for two findings in the change. The refusal comes back as a HookRefused
// carrying the findings with their colour codes gone and without the
// hook's scanning noise, for the builder to fix; once the builder commits
// the fix, the push goes through.
func TestAPushRefusedForFindingsComesBackWithThem(t *testing.T) {
	t.Parallel()
	remote, clone := remoteAndClone(t, "afm/dev-5-x")
	findingsHook(t, clone)
	err := Push(context.Background(), clone, "origin", "afm/dev-5-x")
	var refused *HookRefused
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a HookRefused", err)
	}
	if errors.Is(err, ErrNotMergeable) {
		t.Errorf("err = %v, want it not taken for a branch that does not merge cleanly", err)
	}
	f := refused.Findings
	for _, want := range []string{"probe: 2 new/aggravated error(s)", "src/table.tsx:40 Refactor", "src/form.tsx:12 Refactor", "pre-push: blocked"} {
		if !strings.Contains(f, want) {
			t.Errorf("findings = %q, want them to hold %q", f, want)
		}
	}
	if strings.Contains(f, "\x1b") || strings.Contains(f, "scanning file") || strings.Contains(f, "failed to push some refs") {
		t.Errorf("findings = %q, want no colour codes, no scanning noise and none of git's own lines", f)
	}
	if out := gitT(t, remote, "branch", "--list", "afm/dev-5-x"); out != "" {
		t.Errorf("remote has the branch %q after the hook refused it", out)
	}
	commit(t, clone, "fixed.txt", "fix the findings")
	if err := Push(context.Background(), clone, "origin", "afm/dev-5-x"); err != nil {
		t.Fatalf("Push after the fix: %v", err)
	}
	if got, want := gitT(t, remote, "rev-parse", "refs/heads/afm/dev-5-x"), gitT(t, clone, "rev-parse", "HEAD"); got != want {
		t.Errorf("remote branch at %s, want %s", got, want)
	}
}

// A refusal that is not about the change, as when the hook cannot run or
// cannot reach a service, is not a HookRefused: no fix round can mend it.
func TestAHookThatCannotDoItsJobIsNotAFinding(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, why string }{
		{name: "cannot run", why: "sh: npm: command not found"},
		{name: "network", why: "probe: getaddrinfo ENOTFOUND sonar.example.com"},
		{name: "auth", why: "probe: 403 Forbidden: check SONAR_TOKEN"},
		{name: "timeout", why: "probe: request timed out after 30s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, clone := remoteAndClone(t, "afm/dev-6-x")
			prePush(t, clone, tt.why)
			err := Push(context.Background(), clone, "origin", "afm/dev-6-x")
			var refused *HookRefused
			if err == nil || errors.As(err, &refused) {
				t.Fatalf("err = %v, want a plain error, not a HookRefused", err)
			}
			if !strings.Contains(err.Error(), tt.why) {
				t.Errorf("err = %q, want it to say %q", err, tt.why)
			}
		})
	}
}

// A push that fails with no pre-push hook in the repo is never a
// HookRefused, whatever it says.
func TestAPushWithNoHookIsNeverAFinding(t *testing.T) {
	t.Parallel()
	_, clone := remoteAndClone(t, "afm/dev-7-x")
	gitT(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	err := Push(context.Background(), clone, "origin", "afm/dev-7-x")
	var refused *HookRefused
	if err == nil || errors.As(err, &refused) {
		t.Fatalf("err = %v, want a plain error, not a HookRefused", err)
	}
}
