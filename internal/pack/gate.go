package pack

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/gatecmd"
)

// writeTools are Claude Code's tools that write files or run commands. A
// pack's gate_tools never adds one bare: the reviewer must not change the
// branch it judges, and its shell runs only Bash patterns gatecmd accepts.
var writeTools = []string{"Bash", "Write", "Edit", "MultiEdit", "NotebookEdit"}

// GateSkillName is the skill a gate_skill line invokes: its first word,
// such as "team:branch-review" in "team:branch-review --unattended".
func GateSkillName(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// checkGate refuses a gate_skill that does not start with a skill name,
// gate_tools without a gate_skill, and any gate tool that writes, or runs
// a command that could. Whether a plugin provides the skill is pack check's to say,
// as it looks in the plugins.
func checkGate(skill string, set bool, tools []string) error {
	// A leading dash is a flag, not a skill, though skillName allows it.
	if name := GateSkillName(skill); set && (!skillName.MatchString(name) || strings.HasPrefix(name, "-")) {
		return fmt.Errorf("gate_skill %q does not start with a skill name, such as team:branch-review", skill)
	}
	if len(tools) > 0 && !set {
		return errors.New("gate_tools needs a gate_skill to be used for")
	}
	for _, tool := range tools {
		if err := checkGateTool(tool); err != nil {
			return err
		}
	}
	return nil
}

// checkNotRun refuses gate_may_skip and gate_must_run without a gate_skill,
// whose not-run report they judge, and a blank entry, which would match
// every report.
func checkNotRun(skillSet bool, maySkip, mustRun []string) error {
	for _, f := range []struct {
		name    string
		entries []string
	}{{"gate_may_skip", maySkip}, {"gate_must_run", mustRun}} {
		if len(f.entries) > 0 && !skillSet {
			return fmt.Errorf("%s needs a gate_skill to be used for", f.name)
		}
		if slices.ContainsFunc(f.entries, func(s string) bool { return strings.TrimSpace(s) == "" }) {
			return fmt.Errorf("%s has a blank entry", f.name)
		}
	}
	return nil
}

// gateRun is how the gate skill runs: the flags it is given its ran-checks
// file and notes folder with, whether it runs alongside QA, its time cap,
// and whether afm's own QA is left out.
type gateRun struct {
	ranArg, notesArg string
	withQA, skipsQA  bool
	capText          string
}

// gateRunKeys are the [review] keys gateRun reads, each needing a gate_skill.
var gateRunKeys = []string{"gate_ran_arg", "gate_notes_arg", "gate_with_qa", "gate_time_cap", "qa_with_gate"}

// readGateRun reads gateRun's keys; qa_with_gate left out is true.
func readGateRun(r *reader) gateRun {
	g := gateRun{ranArg: r.str("gate_ran_arg"), notesArg: r.str("gate_notes_arg"), withQA: r.flag("gate_with_qa"), capText: r.str("gate_time_cap")}
	if _, ok := r.t["qa_with_gate"]; ok {
		g.skipsQA = !r.flag("qa_with_gate")
	}
	return g
}

// check refuses any of gateRun's keys without a gate_skill, a flag that is
// not one word starting with a dash, and a cap that is not a positive
// duration.
func (g gateRun) check(t table, skillSet bool) error {
	for _, k := range gateRunKeys {
		if _, ok := t[k]; ok && !skillSet {
			return fmt.Errorf("%s needs a gate_skill to be used for", k)
		}
	}
	for _, f := range []struct{ key, val, eg string }{{"gate_ran_arg", g.ranArg, "--ran-checks"}, {"gate_notes_arg", g.notesArg, "--notes"}} {
		if _, ok := t[f.key]; ok && (!strings.HasPrefix(f.val, "-") || len(strings.Fields(f.val)) != 1 || strings.TrimSpace(f.val) != f.val) {
			return fmt.Errorf("%s %q: give one flag, such as %s", f.key, f.val, f.eg)
		}
	}
	if _, ok := t["gate_time_cap"]; ok {
		if d, err := time.ParseDuration(g.capText); err != nil || d <= 0 {
			return fmt.Errorf("gate_time_cap %q: give a positive duration such as \"45m\"", g.capText)
		}
	}
	return nil
}

// apply sets rv's gate run settings; check has passed.
func (g gateRun) apply(rv *Review) {
	rv.GateRanArg, rv.GateNotesArg, rv.GateWithQA, rv.GateSkipsQA = g.ranArg, g.notesArg, g.withQA, g.skipsQA
	if g.capText != "" {
		rv.GateTimeCap, _ = time.ParseDuration(g.capText)
	}
}

// checkGateTool refuses a blank tool, one holding more than one (a comma
// would smuggle a second past this check into --allowedTools, as would a
// space outside a Bash pattern), a Bash pattern that could write to the
// repo or its remote, and any other write or shell tool.
func checkGateTool(tool string) error {
	name, _, _ := strings.Cut(strings.TrimSpace(tool), "(")
	if strings.Contains(tool, ",") {
		return fmt.Errorf("gate_tools %q: give one tool per entry", tool)
	}
	if p, ok := gatecmd.Pattern(tool); ok {
		if err := gatecmd.CheckPattern(p); err != nil {
			return fmt.Errorf("gate_tools %q is refused: %w", tool, err)
		}
		return nil
	}
	switch {
	case name == "":
		return errors.New("gate_tools has a blank tool")
	case strings.Contains(strings.TrimSpace(tool), " "):
		return fmt.Errorf("gate_tools %q: give one tool per entry", tool)
	case slices.Contains(writeTools, name):
		return fmt.Errorf("gate_tools %q writes files or runs any command; add a Bash pattern for each command, "+
			"such as Bash(go test *), or a tool that reads, such as an MCP query tool", tool)
	}
	return nil
}
