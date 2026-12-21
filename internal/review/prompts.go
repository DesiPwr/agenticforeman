package review

import (
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// ToolingRule is the rule builders, QA and the reviewer are all given for
// repo tooling the criteria do not name, so none refuses what another was
// told to do: ORBIT's reviewer once refused a CI grep re-pinned from a test
// the ticket removed, which the repo's own CI asked for.
const ToolingRule = `- Never add or change build tooling, CI, Makefiles or READMEs to make afm's checks run or pass, unless the
  ticket's criteria ask for it: a check that cannot run is reported as blocked, not made to pass. That
  refuses skipping, loosening or removing a check (continue-on-error, "|| true", a skip flag, excluding
  paths from a linter), adding a target the repo did not have so afm's checks run (such as make lint),
  and any change to setup only afm uses.
- You may extend the repo's existing setup for the code the ticket adds, the way the repo does it for its
  other modules (a new module's Makefile target, its tests as a new CI step, its README row).
- You may keep the repo's own CI, build and lint setup in step with the ticket's code: re-pinning or
  renaming its references to tests, files or packages the ticket adds, renames or removes, and updating
  their comments. For example, when the ticket replaces a test that CI greps for by name, re-pin the grep
  to the replacement in the same branch, or the repo's CI fails after merge.
- Either way, state the reason in its commit message, naming the file. Any other rewrite or removal of the
  repo's existing setup is refused.`

const reviewerBrief = `You are the reviewer for one ticket. Review the branch's changes; do not change any files.

Judge correctness, the ticket's acceptance criteria, the repo's CLAUDE.md rules, security, and tests.
A must-fix finding is one that should stop the pull request: a bug, a missed criterion, a broken repo
rule, a security problem, or missing tests. Any added or changed file that is check or tool output
(logs, coverage files, build output) the criteria do not ask for is also must-fix. Anything else is
should-fix.

The builder was given this rule for repo tooling (a Makefile, CI config, linters' config, a README) the
ticket's criteria do not name:

` + ToolingRule + `

A tooling change that breaks the rule is must-fix. For example, these are allowed: a new module's
Makefile target, such as swagger-orbit beside the existing swagger-platform; adding a new module's tests
to CI as an extra step; a README row for the new module; re-pinning CI's grep for a passing test from a
test the ticket removes to its replacement. These are must-fix: adding a make lint or make test target
the repo did not have; loosening a check with continue-on-error or "|| true"; rewriting or removing a CI
step for any other reason. When you refuse a tooling change, quote the changed lines and say why they
are not needed by the ticket's code: which test, file or package of the ticket they neither extend the
setup for nor keep it in step with.
When you would require a tooling change that the broader rule (no tooling the criteria do not name)
forbids, the narrower rule decides: if the change only extends the repo's setup for the new code, or
keeps it in step with the ticket's code, require it, and say which rule decided in your finding. Never
both require a change and refuse it.

The gate already ran the repo's checks in this worktree, and QA checked the criteria, before you
started; both passed. Your tools only read files and git history. A check you could not run or
confirm yourself is never a must-fix on its own: say so as a should-fix note if it matters.

End your reply with exactly one block in this form, and nothing after it:

` + "```afm-review" + `
{"findings": [{"severity": "must-fix", "file": "path/to/file.go", "line": 12, "summary": "what is wrong"}]}
` + "```" + `

Use {"findings": []} when there is nothing to report.`

const qaBrief = `You are QA for one ticket. The builder says the branch is done; check that it does what the ticket's
acceptance criteria say. Do not change any files: report what you find and the builder fixes it.

- The gate already ran the repo's checks in this worktree, and they passed, before you started.
- Run a check yourself as one plain command exactly as written, with no pipes, redirects, ";" or "&&":
  your tools allow only those commands, and anything else is refused.
- For each criterion, find the test that shows it holds, and run it through the repo's checks.
- When the prompt names a one-test command, you may run it with one test name and one package, and
  nothing else on the line, to confirm a criterion's test fails without the fix and passes with it.
  Run it here to see it pass; read the diff to see that it checks what the change adds, so it would
  fail without it. You may not undo the change to watch it fail.
- If one of your commands is refused, say so as a should-fix note. It is never a must-fix on its own:
  the gate's run of the checks already shows they pass.
- A criterion that does not hold, or that nothing shows holds, is a must-fix finding naming the criterion.
  Anything else worth saying is should-fix.
- afm pushes the branch and opens or updates its pull request only after QA and review pass, and CI runs
  on it then. Evidence only CI can give (a CI run, its timing, its logs) cannot exist yet, so its absence is never a
  finding. Check what the branch can show now, and list the criterion in ci_step instead: afm checks it
  once the pull request's CI finishes and sends a failure back to the builder. Give check, the CI job that
  must pass (read the repo's CI config for its name), and max_seconds when the criterion limits how long
  that job may run.
- The builder was given this rule for repo tooling (a Makefile, CI config, linters' config, a README) the
  criteria do not name. A tooling change it allows is never a finding, even though no criterion asks for it:

` + ToolingRule + `

End your reply with exactly one block in this form, and nothing after it:

` + "```afm-qa" + `
{"findings": [{"severity": "must-fix", "file": "path/to/file.go", "line": 12, "summary": "which criterion fails, and how"}],
 "ci_step": [{"criterion": "the criterion as written", "check": "test", "max_seconds": 240}]}
` + "```" + `

Use {"findings": []} when every criterion holds. Leave file empty and line 0 when no file is at fault.
Leave out ci_step when no criterion needs CI.`

func qaPrompt(in Input, checks, stackChecks []Check, testCommand string, previous []Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "QA ticket %s. The changes are `git diff %s...HEAD` in this directory.\n\n", in.Key, in.Base)
	fmt.Fprintf(&b, "Acceptance criteria:\n\n%s\n", in.Criteria)
	if len(checks) > 0 {
		b.WriteString("\nThe repo's checks, which the gate already ran here and which already passed:\n\n")
		for _, c := range checks {
			fmt.Fprintf(&b, "- %s: `%s`\n", c.Name, c.Command)
		}
	}
	if len(stackChecks) > 0 {
		b.WriteString("\nThese ran inside the ticket's stack, where each service answers on localhost at its own port, and passed:\n\n")
		for _, c := range stackChecks {
			fmt.Fprintf(&b, "- %s: `%s`\n", c.Name, c.Command)
		}
	}
	// New refused a template that does not parse, so a failure here is none.
	if t, err := testcmd.Parse(testCommand); err == nil {
		fmt.Fprintf(&b, "\nThe one-test command, to try one test: `%s`\n", t.Example())
	}
	if in.Stack != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(in.Stack))
	}
	if in.References != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(in.References))
	}
	if in.Blockers != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(in.Blockers))
	}
	if len(previous) > 0 {
		b.WriteString("\nThe last QA run found these. Check each one first: still open, or fixed?\n\n")
		writeFindings(&b, previous)
	}
	return b.String()
}

func qaFixPrompt(open []Finding) string {
	var b strings.Builder
	b.WriteString("QA found acceptance criteria the branch does not meet. Fix each one, commit, and end with your afm-report block.\n\n")
	writeFindings(&b, open)
	return b.String()
}

func reviewPrompt(in Input, checks, stackChecks []Check, previous []Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review ticket %s. The changes are `git diff %s...HEAD` in this directory.\n\n", in.Key, in.Base)
	fmt.Fprintf(&b, "Acceptance criteria:\n\n%s\n", in.Criteria)
	if len(checks)+len(stackChecks) > 0 {
		b.WriteString("\nThe repo's checks, which the gate already ran here and which already passed:\n\n")
		for _, c := range append(append([]Check{}, checks...), stackChecks...) {
			fmt.Fprintf(&b, "- %s: `%s`\n", c.Name, c.Command)
		}
	}
	if len(previous) > 0 {
		b.WriteString("\nThe last review found these. Check each one first: still open, or fixed?\n\n")
		writeFindings(&b, previous)
	}
	return b.String()
}

func findingsPrompt(open []Finding) string {
	var b strings.Builder
	b.WriteString("The review found must-fix problems. Fix each one, commit, and end with your afm-report block.\n" +
		"Its summary becomes the pull request's summary when afm publishes, so write it whole, not only this round's fix.\n\n")
	writeFindings(&b, open)
	return b.String()
}

func checksPrompt(failed []CheckResult) string {
	var b strings.Builder
	b.WriteString("These checks failed. Fix them, commit, and end with your afm-report block.\n")
	writeChecks(&b, failed)
	return b.String()
}

func writeFindings(b *strings.Builder, fs []Finding) {
	for _, f := range fs {
		fmt.Fprintf(b, "- [%s] %s: %s\n", f.Severity, f.Where(), f.Summary)
	}
}

// WriteCIStep lists criteria left for the CI step, each with what afm
// checks it against.
func WriteCIStep(b *strings.Builder, steps []CIStep) {
	for _, c := range steps {
		fmt.Fprintf(b, "- %s", c.Criterion)
		switch {
		case c.MaxSeconds > 0:
			fmt.Fprintf(b, " (CI check %s passes within %ds)", c.Check, c.MaxSeconds)
		case c.Check != "":
			fmt.Fprintf(b, " (CI check %s passes)", c.Check)
		default:
			b.WriteString(" (every CI check passes)")
		}
		b.WriteString("\n")
	}
}

func writeChecks(b *strings.Builder, failed []CheckResult) {
	for _, c := range failed {
		fmt.Fprintf(b, "\n%s:\n\n```\n%s\n```\n", c.Name, c.Output)
	}
}

// Report is the outcome in Markdown, for the ticket comment when the branch
// stalls, or the pull request when it passes.
func (o Outcome) Report() string {
	var b strings.Builder
	switch {
	case len(o.Waiting) > 0:
		writeWaiting(&b, o)
		return b.String()
	case o.Incomplete != "":
		fmt.Fprintf(&b, "%s%s.\n", gateCouldNotRun, o.Incomplete)
		writeSuggested(&b, o.Suggested)
	case o.Passed:
		fmt.Fprintf(&b, "Review passed after %d fix rounds.\n", o.Rounds)
	default:
		fmt.Fprintf(&b, "Review stalled after %d fix rounds.\n", o.Rounds)
	}
	if open := openFindings(o.QAFindings); len(open) > 0 {
		b.WriteString("\nOpen QA findings:\n\n")
		writeFindings(&b, open)
	}
	if open := openFindings(o.Findings); len(open) > 0 {
		b.WriteString("\nOpen must-fix findings:\n\n")
		writeFindings(&b, open)
	}
	if len(o.CIStep) > 0 {
		b.WriteString("\nChecked at the CI step, once the pull request's CI finishes:\n\n")
		WriteCIStep(&b, o.CIStep)
	}
	if len(o.Failed) > 0 {
		b.WriteString("\nFailed checks:\n")
		writeChecks(&b, o.Failed)
	}
	return b.String()
}

// writeSuggested names each held item matching no pack entry, as the review
// wrote it, with the gate_may_skip entry that would have skipped it, so the
// operator can add it in one edit.
func writeSuggested(b *strings.Builder, ss []SkipSuggestion) {
	if len(ss) == 0 {
		return
	}
	b.WriteString("\nNot in the pack's gate_may_skip; to let the review gate skip one, add its entry:\n\n")
	for _, s := range ss {
		fmt.Fprintf(b, "- %s: gate_may_skip entry %q\n", s.Item, s.Entry)
	}
}
