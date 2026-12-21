package hub

import (
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
)

// WithGranted returns s with the shell command patterns the agent's turn
// was granted, such as "make test *", which the pre-tool-use hook holds
// QA's shell commands to.
func (s *Server) WithGranted(patterns []string) *Server {
	c := *s
	c.granted = slices.Clone(patterns)
	return &c
}

// qaCommand denies QA a shell command its turn was not granted, with afm's
// text naming what it may run, where Claude Code's dontAsk mode would
// refuse it with its own. A command that fits a grant whole, or
// whose every part does, is left to QA's tools: this hook only ever refuses
// more. A turn with no grants known is left to QA's tools too.
func (s *Server) qaCommand(in HookInput) (HookOutput, bool) {
	if s.id.Role != RoleQA || in.ToolName != "Bash" || len(s.granted) == 0 {
		return HookOutput{}, false
	}
	cmd := strings.TrimSpace(in.ToolInput.Command)
	// A granted check may itself be a chain, such as cd web && npm test,
	// which its parts would not match. Only such a grant is matched whole:
	// make test * would match make test && rm -rf x whole.
	if slices.ContainsFunc(s.granted, func(p string) bool { return strings.ContainsAny(p, "&|;") && gatecmd.Match(p, cmd) }) {
		return HookOutput{}, false
	}
	if gatecmd.Granted(cmd, s.granted) == nil {
		return HookOutput{}, false
	}
	return deny("afm refused this command: " + cmd + " is not among the commands QA may run. QA may only run " +
		strings.Join(s.granted, ", ") + ", alone or joined with &&, || and ;. Report a check you could not run as a finding."), true
}
