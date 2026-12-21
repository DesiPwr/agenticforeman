package toolallow

import (
	"strings"
	"testing"
)

// A pattern that runs only the command it names is not marked.
func TestRiskLeavesASafePatternUnmarked(t *testing.T) {
	for _, p := range []string{"Bash(npm ci)", "Bash(npm test *)", "Bash(pnpm install *)", "Bash(cargo test *)",
		"Bash(node scripts/build.js)", "Bash(make lint)", "WebFetch"} {
		if got := Risk(p); got != "" {
			t.Errorf("Risk(%q) = %q, want unmarked", p, got)
		}
	}
}

// Each kind of risky pattern is marked with a one-line reason naming it.
func TestRiskMarksEachKindWithAReason(t *testing.T) {
	for _, tc := range []struct{ pattern, reason string }{
		{"Bash(*)", "any program"},
		{"Bash", "any program"},
		{"Bash()", "any program"},
		{"Bash(* install)", "any program"},
		{"Bash(sh *)", "any command through sh"},
		{"Bash(bash -c *)", "any command through bash"},
		{"Bash(/bin/zsh *)", "any command through zsh"},
		{"Bash(xargs *)", "any command through xargs"},
		{"Bash(npx *)", "fetch a package and run it"},
		{"Bash(npx:*)", "fetch a package and run it"},
		{"Bash(npm *)", "fetch a package and run it"},
		{"Bash(pnpm dlx *)", "fetch a package and run it"},
		{"Bash(uvx *)", "fetch a package and run it"},
		{"Bash(curl *)", "download code"},
		{"Bash(wget https://example.com/*)", "download code"},
		{"Bash(node *)", "any code through node"},
		{"Bash(python3 -c *)", "any code through python3"},
	} {
		got := Risk(tc.pattern)
		if !strings.Contains(got, tc.reason) {
			t.Errorf("Risk(%q) = %q, want it to say %q", tc.pattern, got, tc.reason)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("Risk(%q) = %q, want one line", tc.pattern, got)
		}
	}
}
