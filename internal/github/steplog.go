package github

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// LogLines are a job's log lines as afm numbers them, from 1: Actions'
// timestamps taken off. The excerpt a fix prompt quotes and the hub's ci_log
// tool count lines the same way, so a line range one names is the other's.
func LogLines(log string) []string {
	return strings.Split(strings.TrimRight(logStamp.ReplaceAllString(log, ""), "\n"), "\n")
}

// keptBytes bounds the log afm keeps for ci_log: its first lines up to this
// size, so line numbers still match the job's.
const keptBytes = 8 << 20

// KeptLog is the log afm keeps of a job for the builder to read more of,
// numbered as LogLines numbers it.
func KeptLog(lines []string) string {
	n := 0
	for i, l := range lines {
		if n += len(l) + 1; n > keptBytes {
			return strings.Join(lines[:i], "\n")
		}
	}
	return strings.Join(lines, "\n")
}

// stepHeader begins an Actions step in a job's log: Actions writes each
// step's command in a group whose title is "Run <command>". stepEnd is any
// line that ends the step before it: the next step, or the job's own
// cleanup, which carries no group.
var (
	stepHeader = regexp.MustCompile(`^##\[group\]Run `)
	stepEnd    = regexp.MustCompile(`^##\[group\]Run |^Post job cleanup\.$|^Cleaning up orphan processes$`)
	stepError  = regexp.MustCompile(`^##\[error\]`)
)

// firstFailure is a line that says what failed in a step, from the test
// runners and tools CI runs: Go's --- FAIL and FAIL, a panic or race, an
// "Error:" as Playwright, Jest and testify print it, and a failed test's ✘.
var firstFailure = regexp.MustCompile(`--- FAIL|\bFAIL\b|Error:|✘|✗|^panic:|DATA RACE`)

// How much of a long failed step is quoted: lines around its first failure
// and its last lines. A line longer than maxLine is cut, so one huge line
// cannot fill the prompt.
const (
	stepLines   = 80
	failBefore  = 10
	failAfter   = 40
	stepEndKept = 30
	maxLine     = 400
)

// failedStep is the failed step's lines [from, to): the step holding the
// log's first ##[error] line, which Actions writes when a step fails. Steps
// after it, such as uploads, and the job's cleanup are left out. A
// log with no error line is a step of its own.
func failedStep(lines []string) (from, to int) {
	e := -1
	for i, l := range lines {
		if stepError.MatchString(l) {
			e = i
			break
		}
	}
	if e < 0 {
		return 0, len(lines)
	}
	for i := e; i >= 0; i-- {
		if stepHeader.MatchString(lines[i]) {
			from = i
			break
		}
	}
	to = len(lines)
	for i := e + 1; i < len(lines); i++ {
		if stepEnd.MatchString(lines[i]) {
			to = i
			break
		}
	}
	return from, to
}

// StepLog is what of a job's log a fix prompt quotes, at most size bytes:
// its failed step, whole when it fits; else the lines around the step's
// first failure and its last lines, with a note for each run of lines cut.
func StepLog(log string, size int) string {
	lines := LogLines(log)
	from, to := failedStep(lines)
	return excerpt(lines, from, to, size)
}

// span is lines [from, to) of a log.
type span struct{ from, to int }

func (s span) len() int { return s.to - s.from }

func excerpt(lines []string, from, to, size int) string {
	start := from
	if to-from <= stepLines {
		if out := render(lines, start, []span{{from, to}}); len(out) <= size {
			return out
		}
	}
	var keep []span
	// The step's header says what ran: keep it whatever else is cut.
	if stepHeader.MatchString(lines[from]) {
		keep = append(keep, span{from, from + 1})
		from++
	}
	head, end, fail := failureSpan(lines, from, to)
	// Still too long: lines go from whichever part is longer, the failure's
	// from before it first, and never the failure line itself.
	for len(render(lines, start, appendSpans(keep, head, end))) > size {
		if !shrink(&head, &end, fail) {
			break
		}
	}
	out := render(lines, start, appendSpans(keep, head, end))
	if len(out) > size {
		out = strings.ToValidUTF8(out[:size], "")
	}
	return out
}

// shrink takes one line off the longer of head and end: off head, from
// before the failure at line fail first, never the failure line itself;
// off end, from its start, keeping its last line. It reports false when
// nothing more can go.
func shrink(head, end *span, fail int) bool {
	switch {
	case head.len() > end.len() && head.from < fail:
		head.from++
	case head.len() > end.len() && head.to > fail+1:
		head.to--
	case end.len() > 1:
		end.from++
	case head.len() > 0 && head.from < fail:
		head.from++
	case head.len() > 0 && head.to > fail+1:
		head.to--
	default:
		return false
	}
	return true
}

// failureSpan is the lines around the first failure in [from, to), at
// line fail, none when none is marked (fail is then -1), and the lines at
// the step's end, not overlapping them.
func failureSpan(lines []string, from, to int) (head, end span, fail int) {
	head, fail = span{from, from}, -1
	for i := from; i < to; i++ {
		if firstFailure.MatchString(lines[i]) {
			head, fail = span{max(from, i-failBefore), min(to, i+failAfter)}, i
			break
		}
	}
	n := stepEndKept
	if fail < 0 {
		n = stepLines
	}
	return head, span{max(head.to, to-n), to}, fail
}

func appendSpans(keep []span, more ...span) []span {
	out := append([]span(nil), keep...)
	for _, s := range more {
		if s.len() > 0 {
			out = append(out, s)
		}
	}
	return out
}

// render joins the spans' lines, each cut at maxLine, with a note for each
// run of lines cut from start on, before or between them.
func render(lines []string, start int, spans []span) string {
	var out []string
	next := start
	for _, s := range spans {
		if s.from > next {
			out = append(out, cutNote(next, s.from))
		}
		for _, l := range lines[s.from:s.to] {
			out = append(out, cutLine(l))
		}
		next = s.to
	}
	return strings.Join(out, "\n")
}

func cutNote(from, to int) string {
	return fmt.Sprintf("[afm cut lines %d to %d of this job's log: read them with the hub's ci_log tool]", from+1, to)
}

func cutLine(l string) string {
	if len(l) <= maxLine {
		return l
	}
	return strings.ToValidUTF8(l[:maxLine], "") + " [afm cut the rest of this line]"
}

// readStep reads an Actions job's log, and returns what of it a prompt
// quotes, at most size bytes, and the log afm keeps for ci_log. A log that
// cannot be read is said so in its place, and none is kept.
func (c *Client) readStep(ctx context.Context, jobID int64, size int) (quoted, kept string) {
	log, err := c.readLog(ctx, jobID)
	if err != nil {
		return UnreadLog(err), ""
	}
	lines := LogLines(log)
	from, to := failedStep(lines)
	return excerpt(lines, from, to, size), KeptLog(lines)
}
