package review

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The must-fix findings a gate skill's reply gets when its verdict cannot be
// trusted, so an unreadable review never passes.
const (
	gateNoVerdict   = "the review gate gave no verdict"
	gateBlockedBare = "the review gate blocked but named no finding"
)

// gateCouldNotRun starts the reason a ticket is held when its gate review
// could not run what it needed.
const gateCouldNotRun = "the review gate could not run: "

// gateBrief is the reviewer's brief when a pack names its own review skill
// as the gate: run the skill, then report its result in afm's format.
const gateBrief = `You are the reviewer for one ticket. Run the review skill the prompt names on this worktree, exactly as
the prompt invokes it. You never edit files, not even to undo the edit afterwards.

A check that would need an edit, such as a criterion's proof that asks you to break the code once and see
the new test fail, is judged by what you read instead: the builder's evidence for it (its commits, its
report, the test's history) and the code and test themselves. Report it as what you read and what you
concluded, not as a check you could not run, and never put it in not_run.

The skill's reply starts with a marker line in the form <NAME>: <flags>, such as "BRANCH-REVIEW: BLOCKING,
NEEDS-DOC" or "BRANCH-REVIEW: OK". Copy that line exactly, as it is, into the block's marker. If the skill
gave no such line, leave marker empty; never write one yourself.

Then report every finding the skill made: its blocking findings as must-fix, all the rest as should-fix,
each with its file, its line, and why it is a problem in summary. Leave file empty and line 0 when no file
is at fault.

If the skill could not run something it needed (a build, tests, a check, the base branch, a document), say
what in not_run. Leave not_run out only when the skill ran everything it meant to: afm holds a review that
could not run for the operator, and never passes it.

End your reply with exactly one block in this form, and nothing after it:

` + "```afm-review" + `
{"marker": "BRANCH-REVIEW: BLOCKING", "not_run": "the integration tests: the database was out of reach", "findings": [{"severity": "must-fix", "file": "path/to/file.go", "line": 12, "summary": "what is wrong, and why"}]}
` + "```"

// gatePrompt invokes skill on the ticket's branch, adding the base branch
// unless the skill line already names one, with the ticket's key and
// criteria, where the run's reference repos are, and the last round's
// findings to re-check.
func gatePrompt(skill, base string, in Input, previous []Finding) string {
	line := strings.TrimSpace(skill)
	if !slices.ContainsFunc(strings.Fields(line), func(f string) bool { return f == "--base" || strings.HasPrefix(f, "--base=") }) {
		line += " --base " + base
	}
	var b strings.Builder
	fmt.Fprintf(&b, "/%s\n\nTicket %s. The changes are `git diff %s...HEAD` in this directory.\n\n", line, in.Key, in.Base)
	fmt.Fprintf(&b, "Acceptance criteria:\n\n%s\n", in.Criteria)
	if in.Stack != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(in.Stack))
	}
	// Where each reference repo is, as QA is told, so a skill looking for a
	// repo by name finds its read-only copy.
	if in.References != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(in.References))
	}
	if len(previous) > 0 {
		b.WriteString("\nThe last review found these. Check each one first: still open, or fixed?\n\n")
		writeFindings(&b, previous)
	}
	return b.String()
}

// marker is a gate skill's verdict line: a name, a colon, then flags such
// as OK, BLOCKING, NEEDS-DOC or NO-RUNTIME-PLAN.
var marker = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*:\s*([A-Z][A-Z0-9_-]*(?:[\s,]+[A-Z][A-Z0-9_-]*)*)\s*$`)

// verdictFlags are the marker flags that say the review ran in full; any
// other, such as NO-RUNTIME-PLAN or NEEDS-DOC, says it could not.
var verdictFlags = []string{"OK", "BLOCKING"}

// notRun finds a report saying the skill did not run what it needed, as a
// skill with no shell says it.
var notRun = regexp.MustCompile(`(?i)\b(?:nothing was run|(?:tests?|checks?|builds?)\b[^.\n]{0,40}?\b(?:were|was) not run|` +
	`could not run[^.\n:]*|approve-incomplete)`)

// gateVerdict is a gate skill's reply as afm reads it: its findings, its
// marker line, and what it could not run, empty when it ran in full, also
// as a list of items. skipped is what the pack let it leave out, and
// suggested the entries that would have let it leave out the rest.
type gateVerdict struct {
	findings   []Finding
	marker     string
	incomplete string
	notRun     []string
	skipped    string
	suggested  []SkipSuggestion
	// allowed are the skipped items an earlier allowance covered.
	allowed []AllowedSkip
	// evidence are the not-run items left to the builder's evidence, as
	// the gate did not run them only because it may not edit files.
	evidence []string
	// dropped are the not-run items that name no check, or only one the
	// gate ran and passed on the reviewed head.
	dropped []Dropped
}

// flags are a marker's flags, or none when line is not a marker.
func flags(line string) []string {
	m := marker.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return nil
	}
	return strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}

// parseGate reads a gate skill's reply: its afm-review block's findings and
// marker, or the reply's first line when the block carries none, and what
// it could not run. A marker that is missing or unreadable, or one that
// blocks with no must-fix finding, adds a must-fix finding saying so.
func parseGate(text string, earlier ...string) (gateVerdict, error) {
	body, err := blockBody(text, reviewFence, ErrNoReview)
	if err != nil {
		return gateVerdict{}, err
	}
	findings, err := parseFindings(body, ErrNoReview)
	if err != nil {
		return gateVerdict{}, err
	}
	var v struct {
		Marker string `json:"marker"`
		NotRun string `json:"not_run"`
	}
	// parseFindings already read body as JSON, so this cannot fail.
	_ = json.Unmarshal([]byte(body), &v)
	mark := strings.TrimSpace(v.Marker)
	if mark == "" {
		mark = firstLine(text)
	}
	fs := flags(mark)
	why, items := incomplete(fs, v.NotRun, append(slices.Clone(earlier), text)...)
	out := gateVerdict{findings: findings, marker: mark, incomplete: why, notRun: items}
	switch {
	case len(fs) == 0:
		out.findings = append(out.findings, Finding{Severity: MustFix, Summary: gateNoVerdict})
	case slices.Contains(fs, "BLOCKING") && len(openFindings(findings)) == 0:
		out.findings = append(out.findings, Finding{Severity: MustFix, Summary: gateBlockedBare})
	}
	return out, nil
}

// incomplete says what a gate skill could not run, from its marker's flags
// other than OK and BLOCKING, the block's not_run, and its replies' reports
// outside the block saying something was not run (see reportNotRun). Empty means it ran in full. It
// also gives each thing not run as an item: one per marker flag, one per
// part of not_run, and one per report match, for gate_may_skip to judge.
func incomplete(fs []string, reported string, replies ...string) (string, []string) {
	var why, items []string
	if other := slices.DeleteFunc(slices.Clone(fs), func(f string) bool { return slices.Contains(verdictFlags, f) }); len(other) > 0 {
		why = append(why, "its marker says "+strings.Join(other, ", "))
		for _, f := range other {
			items = append(items, "its marker says "+f)
		}
	}
	if r := plain(reported); r != "" {
		why = append(why, r)
		items = append(items, splitNotRun(r)...)
	}
	// With nothing from the marker or the block, a report's words must name
	// something to hold the ticket.
	bare := len(items) == 0
	for _, reply := range replies {
		report, _, _ := strings.Cut(reply, reviewFence)
		for _, m := range reportNotRun(report) {
			if slices.Contains(why, m) || bare && namesNothing(m) {
				continue
			}
			why = append(why, m)
			items = append(items, m)
		}
	}
	return strings.Join(why, "; "), items
}

// splitNotRun splits a not_run report into its items at semicolons and
// line breaks outside brackets, so an aside such as "(see above; no shell)"
// stays with its item.
func splitNotRun(s string) []string {
	var items []string
	depth, start := 0, 0
	add := func(end int) {
		if item := plain(s[start:end]); item != "" {
			items = append(items, item)
		}
	}
	for i, r := range s {
		switch {
		case r == '(' || r == '[':
			depth++
		case (r == ')' || r == ']') && depth > 0:
			depth--
		case (r == ';' || r == '\n') && depth == 0:
			add(i)
			start = i + 1
		}
	}
	add(len(s))
	return items
}

// firstLine is text's first non-blank line, trimmed.
func firstLine(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return ""
}
