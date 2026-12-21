package claudecli

import (
	"bufio"
	"os"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// hookFailures is the file in a turn's folder its failed hook calls are
// written to.
const hookFailures = "hook-failures.log"

// loggedHook wraps each hook command so that one ending in failure, afm's
// own or a shell's that could not start afm at all, adds a line to the
// file the variable logEnv names. The CLI goes on after a hook that fails
// as if it said nothing, so without this a guard that never decided
// anything would leave no trace. An empty logEnv wraps nothing.
func loggedHook(command func(event, root string) string, logEnv string) func(event, root string) string {
	if logEnv == "" {
		return command
	}
	return func(event, root string) string {
		return "(" + command(event, root) + "); s=$?; [ $s -eq 0 ] || echo \"" + event +
			" hook exited $s\" >> \"$" + logEnv + "\"; exit $s"
	}
}

// logHookFailures logs each line of a turn's failure file under the turn's
// agent, its ticket and role.
func (a *Adapter) logHookFailures(path string, agent runtime.Agent) {
	if a.cfg.Log == nil {
		return
	}
	f, err := os.Open(path) //nolint:gosec // the turn's own file, in the folder afm made for it
	if err != nil {
		return // no hook call failed
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			a.cfg.Log.Warn("afm hook failed", "ticket", agent.Ticket, "role", agent.Role, "agent", agent.Name, "failure", line)
		}
	}
}

// grantedPatterns are the Bash patterns among a turn's --allowedTools, such
// as "make test *" for Bash(make test *), in order.
func grantedPatterns(args []string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--allowedTools" {
			continue
		}
		for tool := range strings.SplitSeq(args[i+1], ",") {
			inner, ok := strings.CutPrefix(strings.TrimSpace(tool), "Bash(")
			if ok && strings.HasSuffix(inner, ")") {
				out = append(out, strings.TrimSpace(strings.TrimSuffix(inner, ")")))
			}
		}
	}
	return out
}
