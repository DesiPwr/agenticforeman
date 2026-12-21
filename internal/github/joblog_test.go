package github

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// sonarLog is the end of the SonarQube job's log, its
// colour codes as Actions keeps them.
const sonarLog = "2026-12-09T10:00:00.0000000Z \x1b[36;1mbash scripts/sonar.sh\x1b[0m\n" +
	"2026-12-09T10:00:01.0000000Z \x1b[31mERROR\x1b[0m Analysis never reached SonarQube (scanner exited 1). " +
	"This is a scan failure, not a quality gate failure.\n" +
	"2026-12-09T10:00:02.0000000Z ##[error]Process completed with exit code 1.\n"

const sonarPlain = "bash scripts/sonar.sh\nERROR Analysis never reached SonarQube (scanner exited 1). " +
	"This is a scan failure, not a quality gate failure.\n##[error]Process completed with exit code 1."

// gh 2.106 refuses a log holding colour codes unless told to
// allow them; afm allows them when its gh has the flag, reads as before
// when it has not, and takes the codes out either way.
func TestJobLogWithColourCodes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		old  bool
		// flagged is how many of the four reads carry the flag: an old gh
		// is asked with it once only, as afm remembers it lacks it.
		flagged int
	}{
		{name: "gh that refuses escape sequences without the flag", flagged: 4},
		{name: "gh without the flag", old: true, flagged: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			if tt.old {
				put(t, dir, "old-gh", "")
			}
			put(t, dir, jobLog, ok(sonarLog))
			readSonar(t, c)
			if got := flaggedCalls(t, dir); got != tt.flagged {
				t.Errorf("%d calls carried --allow-escape-sequences, want %d", got, tt.flagged)
			}
		})
	}
}

// readSonar reads job 7's Sonar log four ways and checks each comes whole,
// with no escape sequences, and reaches the infrastructure rule.
func readSonar(t *testing.T, c *Client) {
	t.Helper()
	ctx := context.Background()
	for range 2 {
		if got := c.JobLog(ctx, 7); got != sonarPlain {
			t.Fatalf("JobLog = %q, want the log whole, no escape sequences", got)
		}
	}
	if got := c.logFailures(ctx, 7, logBytes); strings.Contains(got, "\x1b") || !strings.Contains(got, "not a quality gate failure") {
		t.Errorf("logFailures = %q, want the failure lines without escape sequences", got)
	}
	if got := InfraFailure(c.JobLog(ctx, 7)); !strings.Contains(got, "scan failure, not a quality gate failure") {
		t.Errorf("InfraFailure = %q, want the Sonar line", got)
	}
}

func flaggedCalls(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	for _, call := range calls(t, dir) {
		if slices.Contains(call.Args, allowEscapes) {
			n++
		}
	}
	return n
}

// A log afm cannot read says why, in gh's words.
func TestJobLogThatCannotBeReadSaysWhy(t *testing.T) {
	t.Parallel()
	c, _ := fakeClient(t)
	got := c.JobLog(context.Background(), 8)
	if !IsUnreadLog(got) || !strings.Contains(got, "not found") {
		t.Errorf("JobLog = %q, want a note that the log could not be read, with gh's reason", got)
	}
	if why := UnreadWhy(got); why == "" || strings.HasPrefix(why, unreadLog) || strings.HasSuffix(why, ")") {
		t.Errorf("UnreadWhy = %q, want gh's reason alone", why)
	}
	if why := UnreadWhy("a log"); why != "" {
		t.Errorf("UnreadWhy of a log = %q, want empty", why)
	}
}

func TestStripEscapes(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		{"plain", "plain"},
		{"\x1b[31mred\x1b[0m", "red"},
		{"\x1b[1;32;40mbold\x1b[m", "bold"},
		{"\x1b[2K\x1b[1Gline", "line"},
		{"\x1b[?25lcursor\x1b[?25h", "cursor"},
		{"\x1b]8;;https://x\x07link\x1b]8;;\x07", "link"},
		{"\x1b]0;title\x1b\\text", "text"},
		{"\x1b(Bcharset", "charset"},
		{"a\x1b", "a"},
	}
	for _, tt := range tests {
		if got := stripEscapes(tt.in); got != tt.want {
			t.Errorf("stripEscapes(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
