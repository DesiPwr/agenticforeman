package toolallow

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// fetchers fetch a package from a registry and run it, so a pattern for
// one runs code nobody has read. The single words always do; the others do
// only through the subcommand named.
var fetchers = []string{"npx", "pnpx", "bunx", "uvx", "npm exec", "pnpm dlx", "pnpm exec", "yarn dlx", "bun x", "pipx run"}

// downloaders fetch whatever URL they are given, which a builder can then run.
var downloaders = []string{"curl", "wget"}

// interpreters run code given on their command line, such as node -e.
var interpreters = []string{"node -e", "python -c", "python3 -c", "ruby -e", "perl -e", "php -r", "deno eval", "bun -e", "lua -e"}

// risks are the kinds of risky command, each with its reason, the first
// match winning.
var risks = []struct {
	commands []string
	reason   string
}{
	{wrappers, "runs any command through %s"},
	{fetchers, "can fetch a package and run it, through %s"},
	{downloaders, "can download code from anywhere with %s, for the builder to run"},
	{interpreters, "runs any code through %s"},
}

// Risk says in one line why an added pattern lets a builder run any
// program or fetch and run code, so a person sees it before approving the
// plan, or returns "" for a pattern that runs only what it names. It reads
// any pattern, including ones Check refuses, and never refuses one itself.
func Risk(pattern string) string {
	p := strings.TrimSpace(pattern)
	if p == "Bash" || p == "Bash()" {
		return "runs any program"
	}
	if !strings.HasPrefix(p, "Bash(") || !strings.HasSuffix(p, ")") {
		return ""
	}
	cmd := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(p, "Bash("), ")"))
	// npx:* is npx followed by anything.
	if c, ok := strings.CutSuffix(cmd, ":*"); ok {
		cmd = c + " *"
	}
	words := strings.Fields(cmd)
	if len(words) == 0 || strings.Contains(words[0], "*") {
		return "runs any program: its command name is a wildcard"
	}
	// A path names the same program as its base name: /bin/sh is sh.
	words[0] = path.Base(words[0])
	m, err := glob(strings.Join(words, " "))
	if err != nil {
		return ""
	}
	for _, r := range risks {
		if c := matching(words[0], m, r.commands); c != "" {
			return fmt.Sprintf(r.reason, c)
		}
	}
	return ""
}

// matching is the first of commands the pattern runs, named as its command
// or matched with any argument, or "" for none.
func matching(first string, m *regexp.Regexp, commands []string) string {
	for _, c := range commands {
		if first == c || m.MatchString(c+" x") {
			return c
		}
	}
	return ""
}
