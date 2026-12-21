package github

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// allowEscapes is the flag gh 2.106 needs to print a response holding
// terminal escape sequences, as most Actions logs do with their colour
// codes; without it gh prints nothing and exits 1.
const allowEscapes = "--allow-escape-sequences"

// readLog reads an Actions job's whole log, its escape sequences taken out.
// It asks gh to print escape sequences, and once a gh from before that flag
// says it does not know it, asks as before from then on.
func (c *Client) readLog(ctx context.Context, jobID int64) (string, error) {
	path := fmt.Sprintf("repos/%s/actions/jobs/%d/logs", c.repo, jobID)
	if !c.noAllowEscapes.Load() {
		r, err := c.api(ctx, "api", "-i", allowEscapes, "-X", "GET", path)
		if err == nil {
			return stripEscapes(r.body), nil
		}
		if !strings.Contains(err.Error(), "unknown flag: "+allowEscapes) {
			return "", err
		}
		c.noAllowEscapes.Store(true)
	}
	r, err := c.api(ctx, "api", "-i", "-X", "GET", path)
	if err != nil {
		return "", err
	}
	return stripEscapes(r.body), nil
}

// escapes are terminal escape sequences: CSI (colours, cursor moves), OSC
// (titles, links) ended by BEL or ST, two-byte ones such as a charset
// choice, and a lone ESC left at the end.
var escapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]|\x1b`)

// stripEscapes takes terminal escape sequences out of s, so a log's text
// reads as its words: the rules match them, and a builder reads them.
func stripEscapes(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	return escapes.ReplaceAllString(s, "")
}

// UnreadWhy is why afm could not read a log, gh's words, when log is
// UnreadLog's note; "" for a log afm read.
func UnreadWhy(log string) string {
	if !IsUnreadLog(log) {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(log, unreadLog), ")")
}
