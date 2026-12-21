package toolallow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// BuilderArgsDenying are BuilderArgs with deny refused too, after afm's
// own refused commands. Claude Code refuses a disallowed tool whatever
// allowed pattern matches it, so a repo's deny holds even over Bash(make *).
func BuilderArgsDenying(extra, deny []string) []string {
	return WithDenied(BuilderArgs(extra), deny)
}

// WithDenied adds deny to an agent's flags as disallowed tools, joining
// the ones it already refuses, if any.
func WithDenied(args, deny []string) []string {
	if len(deny) == 0 {
		return args
	}
	out := slices.Clone(args)
	if i := slices.Index(out, "--disallowedTools"); i >= 0 && i+1 < len(out) {
		out[i+1] = strings.Join(append([]string{out[i+1]}, deny...), ",")
		return out
	}
	return append(out, "--disallowedTools", strings.Join(deny, ","))
}

// CheckDeny refuses a pattern a repo's builders cannot be refused, saying
// why: only a Bash(...) command pattern, one per entry, is taken.
func CheckDeny(pattern string) error {
	p := strings.TrimSpace(pattern)
	switch {
	case p == "":
		return errors.New("is blank")
	case strings.Contains(p, ","):
		return fmt.Errorf("%q must not hold a comma: give each pattern on its own", p)
	case !strings.HasPrefix(p, "Bash(") || !strings.HasSuffix(p, ")"):
		return fmt.Errorf("%q is not a command pattern: give Bash(...), such as Bash(make apply*)", p)
	case strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(p, "Bash("), ")")) == "":
		return fmt.Errorf("%q names no command", p)
	}
	return nil
}
