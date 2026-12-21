package toolallow

import (
	"strings"
	"testing"
)

func TestCheckTakesACommandPattern(t *testing.T) {
	for _, p := range []string{"Bash(npm *)", "Bash(npx *)", "Bash(npm ci)", "Bash(pnpm install *)", "Bash(cargo test *)"} {
		if err := Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want nil", p, err)
		}
	}
}

func TestCheckRefusesWithTheReason(t *testing.T) {
	for _, tc := range []struct{ pattern, reason string }{
		{"", "blank"},
		{"   ", "blank"},
		{"Bash", "every command"},
		{"Bash()", "every command"},
		{"Bash(*)", "git"},
		{"Bash(git push *)", "git"},
		{"Bash(git rebase *)", "git"},
		{"Bash(git reset *)", "git"},
		{"Bash(git *)", "git"},
		{"Bash(git:*)", "git"},
		{"Bash(g*)", "git"},
		{"Bash(* push *)", "git push"},
		{"Bash(git -C . push *)", "git"},
		{"Bash(* install)", "wildcard"},
		{"Bash(n*m install)", "wildcard"},
		{"Bash(/usr/bin/git *)", "git"},
		{"Bash(./git *)", "git"},
		{"Bash(GIT_DIR=. git *)", "setting"},
		{"Bash(FOO=1 npm *)", "setting"},
		{"Bash(/bin/sh -c *)", "shell"},
		{"Bash(sh *)", "shell"},
		{"Bash(bash -c *)", "shell"},
		{"Bash(env *)", "shell"},
		{"Bash(npm *),Bash(git push *)", "comma"},
		{"Read", "Bash(...)"},
		{"WebFetch(domain:example.com)", "Bash(...)"},
		{"mcp__other", "Bash(...)"},
	} {
		err := Check(tc.pattern)
		if err == nil {
			t.Errorf("Check(%q) = nil, want it refused", tc.pattern)
			continue
		}
		if !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("Check(%q) = %v, want the reason to name %q", tc.pattern, err, tc.reason)
		}
	}
}

// Every command the builder's disallowed list names is refused, so a pattern
// added to the list later is refused too without a change here.
func TestCheckRefusesEveryDisallowedCommand(t *testing.T) {
	for _, d := range BuilderDisallowed {
		if err := Check(d); err == nil {
			t.Errorf("Check(%q) = nil, want the disallowed pattern refused", d)
		}
	}
}

func TestBuilderArgsDefault(t *testing.T) {
	got := strings.Join(BuilderArgs(nil), " ")
	want := "--permission-mode acceptEdits --allowedTools " + strings.Join(BuilderAllowed, ",") +
		" --disallowedTools " + strings.Join(BuilderDisallowed, ",")
	if got != want {
		t.Errorf("BuilderArgs(nil) =\n%s\nwant\n%s", got, want)
	}
}

func TestBuilderArgsAddsPatternsAndKeepsTheDisallowedList(t *testing.T) {
	args := BuilderArgs([]string{"Bash(npm *)", "Bash(npx *)"})
	allowed, disallowed := flagValue(args, "--allowedTools"), flagValue(args, "--disallowedTools")
	if allowed != strings.Join(BuilderAllowed, ",")+",Bash(npm *),Bash(npx *)" {
		t.Errorf("allowed = %s", allowed)
	}
	if disallowed != strings.Join(BuilderDisallowed, ",") {
		t.Errorf("disallowed = %s", disallowed)
	}
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
