// Package cmdout cuts a failed command's output down to what a person
// reads as its reason. A hook or prepare step can print thousands of lines
// of its own log in colour; a stall reason built from all of it hides the
// one line that says why.
package cmdout

import (
	"regexp"
	"strings"
)

var (
	// colour matches terminal escape sequences: colours and cursor moves
	// (CSI), titles and links (OSC), and any other two-byte escape.
	colour = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-Z\\-_])`)
	// errorLine matches a line of command output that says why it failed.
	errorLine = regexp.MustCompile(`(?i)error|fatal|fail|refus|reject|denied|conflict|cannot|can't|not merge`)
)

// whyLines and whyBytes bound what Why keeps of a command's output.
const (
	whyLines = 6
	whyBytes = 800
)

// Strip is s with its terminal colour codes and other escapes removed.
func Strip(s string) string { return colour.ReplaceAllString(s, "") }

// Why is the part of a failed command's output that says why it failed:
// colour codes and overwritten progress lines gone, cut to its last error
// lines (or its last lines, when none reads as an error).
func Why(out string) string {
	var lines, errs []string
	for _, l := range strings.Split(Strip(out), "\n") {
		if l = lastSegment(l); l != "" {
			lines = append(lines, l)
			if errorLine.MatchString(l) {
				errs = append(errs, l)
			}
		}
	}
	if len(errs) > 0 {
		lines = errs
	}
	s := strings.Join(lines[max(0, len(lines)-whyLines):], "\n")
	if len(s) > whyBytes {
		s = "..." + s[len(s)-whyBytes:]
	}
	return s
}

// findingsBytes bounds what Findings keeps.
const findingsBytes = 6000

// Findings is what a refusing hook reported, for the builder to fix:
// colour codes, overwritten progress lines, blank lines and git's own push
// failure line gone, from its first error line on (or all of it, when none
// reads as an error), cut to its last findingsBytes. Unlike Why it keeps
// the lines between error lines, as a linter's findings rarely say error.
func Findings(out string) string {
	var lines []string
	first := -1
	for _, l := range strings.Split(Strip(out), "\n") {
		l = lastSegment(l)
		if l == "" || strings.HasPrefix(l, "error: failed to push some refs") {
			continue
		}
		if first < 0 && errorLine.MatchString(l) {
			first = len(lines)
		}
		lines = append(lines, l)
	}
	s := strings.Join(lines[max(first, 0):], "\n")
	if len(s) > findingsBytes {
		s = "..." + s[len(s)-findingsBytes:]
	}
	return s
}

// lastSegment is what a terminal shows of a line a command rewrote with
// carriage returns: its last non-empty part.
func lastSegment(l string) string {
	parts := strings.Split(l, "\r")
	for i := len(parts) - 1; i >= 0; i-- {
		if p := strings.TrimSpace(parts[i]); p != "" {
			return p
		}
	}
	return ""
}
