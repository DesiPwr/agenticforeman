// Package toolallow holds the builder's Claude Code tool lists and checks the
// patterns a run adds to them, such as Bash(npm *) for a repo whose toolchain
// is not Go.
package toolallow

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// BuilderAllowed are the tools every builder may use. mcp__afm is every tool
// of the hub's MCP server, which the conductor names "afm".
var BuilderAllowed = []string{
	"mcp__afm", "Bash(go *)", "Bash(gofmt *)", "Bash(make *)", "Bash(git add *)", "Bash(git commit *)",
	"Bash(git status *)", "Bash(git diff *)", "Bash(git log *)", "Bash(git show *)",
}

// BuilderDisallowed are the commands afm keeps for itself. Claude Code
// refuses them even when an allowed pattern matches.
var BuilderDisallowed = []string{"Bash(git push *)", "Bash(git rebase *)", "Bash(git reset *)"}

// BuilderArgs let a builder edit files and run the commands building needs,
// with extra added to its allowed tools, and refuse the ones afm keeps for
// itself. extra must each have passed Check.
func BuilderArgs(extra []string) []string {
	return []string{
		"--permission-mode", "acceptEdits",
		"--allowedTools", strings.Join(slices.Concat(BuilderAllowed, extra), ","),
		"--disallowedTools", strings.Join(BuilderDisallowed, ","),
	}
}

// wrappers run whatever command they are given, so a pattern for one would
// let a builder run git push through it.
var wrappers = []string{"sh", "bash", "zsh", "dash", "ksh", "fish", "env", "xargs", "eval", "exec", "sudo", "command", "nohup", "time", "nice"}

// Check refuses a pattern a run may not add to the builder's tools, saying
// why. Only Bash(...) command patterns are taken, and never one that could
// run git (a run may not widen the builder's git commands, and git push,
// rebase and reset are never allowed) or a shell or wrapper that could run
// it. The disallowed list still wins in Claude Code whatever is added.
func Check(pattern string) error {
	p := strings.TrimSpace(pattern)
	switch {
	case p == "":
		return errors.New("is blank")
	case strings.Contains(p, ","):
		return fmt.Errorf("%q must not hold a comma: give each pattern on its own", p)
	case p == "Bash" || p == "Bash()":
		return fmt.Errorf("%q would allow every command", p)
	case !strings.HasPrefix(p, "Bash(") || !strings.HasSuffix(p, ")"):
		return fmt.Errorf("%q is not a command pattern: only Bash(...) patterns may be added to the builder's tools", p)
	}
	cmd := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(p, "Bash("), ")"))
	if cmd == "" {
		return fmt.Errorf("%q would allow every command", p)
	}
	m, err := glob(cmd)
	if err != nil {
		return fmt.Errorf("%q: %w", p, err)
	}
	word := strings.Fields(cmd)[0]
	// A leading VAR=value sets the command's environment, such as GIT_DIR
	// for a git run under it, so no added pattern may start with one.
	if strings.Contains(word, "=") {
		return fmt.Errorf("%q starts with the setting %s: an added pattern must start with the command itself", p, word)
	}
	// A path names the same program as its base name: /usr/bin/git is git.
	first := path.Base(word)
	for _, s := range gitSamples() {
		if first == "git" || m.MatchString(s) {
			return fmt.Errorf("%q could run git, such as %q: a run may not add git commands, "+
				"and git push, git rebase and git reset are never allowed", p, s)
		}
	}
	// A wildcard in the command's name could be any program, and its * can
	// also take in git's own flags, as git -C . push does under the
	// disallowed list's Bash(git push *).
	if strings.Contains(word, "*") {
		return fmt.Errorf("%q has a wildcard in its command name %s: it could run any program, git push included", p, word)
	}
	for _, w := range wrappers {
		if first == w || m.MatchString(w+" x") {
			return fmt.Errorf("%q could run any command through the shell or wrapper %s, git push included", p, w)
		}
	}
	return nil
}

// gitSamples are commands a pattern that could run git would match: git
// itself and each disallowed command.
func gitSamples() []string {
	out := []string{"git", "git x"}
	for _, d := range BuilderDisallowed {
		cmd := strings.TrimSuffix(strings.TrimPrefix(d, "Bash("), ")")
		out = append(out, strings.ReplaceAll(cmd, "*", "x"))
	}
	return out
}

// glob is how Claude Code reads a command pattern: * matches anything, and
// a trailing :* matches any command starting with what comes before it.
func glob(cmd string) (*regexp.Regexp, error) {
	if c, ok := strings.CutSuffix(cmd, ":*"); ok {
		cmd = c + "*"
	}
	parts := strings.Split(cmd, "*")
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$")
	if err != nil {
		return nil, fmt.Errorf("read pattern: %w", err)
	}
	return re, nil
}
