package review

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Waiver is a person's decision to keep what one review finding asked to
// undo. A builder once kept a CI change a person wanted, the gate
// raised it again each round, and neither a resume note nor a decision
// answer reached the gate: it is enforced here, in code, so a waived
// finding never goes back to the builder as must-fix.
type Waiver struct {
	File    string
	Rule    string
	Summary string
	Note    string
	By      string
	Via     string // "decision <id>" or "resume"
}

// WaiverOf is a person's waiver of f, with their note.
func WaiverOf(f Finding, note, by, via string) Waiver {
	return Waiver{File: f.File, Rule: f.Rule, Summary: f.Summary, Note: strings.TrimSpace(note), By: by, Via: via}
}

// waivedMark starts a waived finding's summary, so the pull request and the
// ticket page show who waived it.
const waivedMark = "Waived by a person"

// IsWaived reports whether f is a finding a person waived.
func IsWaived(f Finding) bool { return strings.HasPrefix(f.Summary, waivedMark) }

// Covers reports whether w waives f: a must-fix on the same file, under
// the same rule. Two findings that both name a rule, as afm's own do, are
// the same rule only when the names match; otherwise the summaries must be
// about the same thing, as agents word one finding differently each round.
func (w Waiver) Covers(f Finding) bool {
	if f.Severity != MustFix || path.Clean(f.File) != path.Clean(w.File) {
		return false
	}
	if w.Rule != "" && f.Rule != "" {
		return w.Rule == f.Rule
	}
	return sameProblem(w.Summary, f.Summary)
}

// sameProblem reports whether two summaries share most of their longer
// words, counted against the shorter one.
func sameProblem(a, b string) bool {
	wa, wb := longWords(a), longWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return false
	}
	shared := 0
	for _, w := range wa {
		if slices.Contains(wb, w) {
			shared++
		}
	}
	return shared*5 >= min(len(wa), len(wb))*3
}

func longWords(s string) []string {
	var out []string
	for _, w := range words(s) {
		if len(w) >= 4 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// Waive turns each must-fix finding a waiver covers into a should-fix
// saying who waived it and why, so it no longer blocks the ticket but stays
// in sight. The rest are returned as they are.
func Waive(fs []Finding, ws []Waiver) []Finding {
	if len(ws) == 0 {
		return fs
	}
	out := make([]Finding, len(fs))
	for i, f := range fs {
		out[i] = f
		j := slices.IndexFunc(ws, func(w Waiver) bool { return w.Covers(f) })
		if j < 0 {
			continue
		}
		w := ws[j]
		out[i].Severity = ShouldFix
		out[i].Summary = fmt.Sprintf("%s (%s, %s): %s. The finding was: %s", waivedMark, w.By, w.Via, noteOr(w.Note), f.Summary)
	}
	return out
}

func noteOr(note string) string {
	if note == "" {
		return "no note"
	}
	return strings.TrimRight(note, ". ")
}

// Waived are the findings a person waived, from QA and the review, for the
// pull request to list.
func (o Outcome) Waived() []Finding {
	var out []Finding
	for _, f := range slices.Concat(o.QAFindings, o.Findings) {
		if IsWaived(f) {
			out = append(out, f)
		}
	}
	return out
}

// waiversNote tells QA or the reviewer what a person waived, so they do
// not raise it as must-fix again.
func waiversNote(ws []Waiver) string {
	if len(ws) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nA person waived these findings on this ticket: they keep the change. Do not report them as must-fix again; " +
		"a different problem, in another file or under another rule, is still a finding:\n\n")
	for _, w := range ws {
		fmt.Fprintf(&b, "- %s: %s (waived by %s, %s: %s)\n", w.File, w.Summary, w.By, w.Via, noteOr(w.Note))
	}
	return b.String()
}

var (
	waiveWord   = regexp.MustCompile(`(?i)\bwaiv(e|ed|es|ing|er)\b`)
	theFinding  = regexp.MustCompile(`(?i)\b(the|this|that)\s+(finding|must-fix)\b`)
	pathBetween = `(^|[^A-Za-z0-9_./-])%s($|[^A-Za-z0-9_/-])`
)

// NamedIn are the open findings a person's note waives: it must ask to
// waive, and name each finding by its file, as a path or the file's name,
// or, when only one finding is open, as "the finding". A note that asks to
// waive but names none of them waives nothing.
func NamedIn(note string, open []Finding) []Finding {
	if !waiveWord.MatchString(note) {
		return nil
	}
	var out []Finding
	for _, f := range open {
		if f.File != "" && (namesFile(note, f.File) || namesFile(note, path.Base(f.File))) {
			out = append(out, f)
		}
	}
	if len(out) == 0 && len(open) == 1 && theFinding.MatchString(note) {
		out = open
	}
	return out
}

// AsksToWaive reports whether a note asks to waive a finding at all.
func AsksToWaive(note string) bool { return waiveWord.MatchString(note) }

func namesFile(note, file string) bool {
	re := regexp.MustCompile(fmt.Sprintf(pathBetween, regexp.QuoteMeta(file)))
	return re.MatchString(note)
}

// LastOpen are the must-fix findings of the last QA or review round among
// recorded, the bodies of a ticket's EventQAFindings and
// EventReviewFindings events, oldest first: what is open on the ticket.
func LastOpen(recorded []string) []Finding {
	for i := len(recorded) - 1; i >= 0; i-- {
		var r Recorded
		if json.Unmarshal([]byte(recorded[i]), &r) != nil {
			continue
		}
		return openFindings(r.Findings)
	}
	return nil
}
