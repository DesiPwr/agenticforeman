package github

import (
	"context"
	"regexp"
	"strings"
)

// failureMark is a log line that says what failed: a Go test or package
// failing, a panic, a race, or an Actions step's error.
var failureMark = regexp.MustCompile(`--- FAIL|^FAIL(\s|$)|^panic:|DATA RACE|##\[error\]`)

// How much of a log each failure line brings with it: the line before, for
// the test's last output, and those after, where Go prints its messages.
const (
	failureBefore = 1
	failureAfter  = 4
	// failureLines bounds the lines quoted in all, so a run with hundreds
	// of failures still fits a prompt.
	failureLines = 80
)

// failureGap stands for the lines left out between two failures.
const failureGap = "..."

// FailureLines are the lines of a CI log around what failed, in order, with
// failureGap between failures far apart, and none when the log marks no
// failure. Actions' timestamps are taken off.
func FailureLines(log string) []string {
	lines := strings.Split(strings.TrimRight(logStamp.ReplaceAllString(log, ""), "\n"), "\n")
	var out []string
	next := 0 // the first line not yet quoted
	for i, l := range lines {
		if !failureMark.MatchString(l) {
			continue
		}
		// A failure inside the last one's lines extends them.
		from, to := max(next, i-failureBefore), min(len(lines), i+failureAfter+1)
		if to <= from {
			continue
		}
		if len(out) > 0 && from > next {
			out = append(out, failureGap)
		}
		out = append(out, lines[from:to]...)
		next = to
		if len(out) >= failureLines {
			return out[:failureLines]
		}
	}
	return out
}

// failures is what of a log afm quotes: its failure lines, at most size
// bytes from the first, or its end when it marks no failure.
func failures(log string, size int) string {
	lines := FailureLines(log)
	if len(lines) == 0 {
		return tail(log, size)
	}
	out := strings.Join(lines, "\n")
	if len(out) > size {
		out = out[:size]
	}
	return out
}

// logFailures reads an Actions job's log and quotes its failures, at most
// size bytes. A log that cannot be read is said so in its place.
func (c *Client) logFailures(ctx context.Context, jobID int64, size int) string {
	log, err := c.readLog(ctx, jobID)
	if err != nil {
		return UnreadLog(err)
	}
	return failures(log, size)
}

// unreadLog begins what stands in for a log GitHub would not serve.
const unreadLog = "(the log could not be read: "

// UnreadLog is what stands in for a job's log GitHub would not serve, with
// why: the failure is still worth acting on.
func UnreadLog(err error) string { return unreadLog + err.Error() + ")" }

// IsUnreadLog reports whether log is UnreadLog's note rather than a log.
// Its error is GitHub's in reading the log, never the job's, so a 5xx in it
// says nothing about how the job ran.
func IsUnreadLog(log string) bool { return strings.HasPrefix(log, unreadLog) }
