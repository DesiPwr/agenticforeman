package review

import (
	"regexp"
	"slices"
	"strings"
)

// A gate reviewer's report is prose and markdown, so words such as "could
// not run" also turn up in a section's title, in a sentence saying there was
// no such thing, or in a fragment naming nothing. None of these is a check
// that did not run.

// couldNotRun begins the matches of notRun that need that care; its other
// matches are statements on their own.
const couldNotRun = "could not run"

var (
	// heading is a markdown heading line.
	heading = regexp.MustCompile(`^\s*(?:[-*+]\s+)?#{1,6}\s`)
	// boldLabel is a line that is a bold title: bold text not ending a
	// sentence, then nothing, a colon or "none".
	boldLabel = regexp.MustCompile(`(?i)^\s*(?:(?:[-*+]|\d+\.)\s+)?(?:\*\*|__)[^*\n]*[^*.!?\n](?:\*\*|__)\s*:?\s*(?:(?:none|n/a|nothing)\.?)?\s*$`)
	// negatedBefore ends the words before a match that says there was
	// nothing it could not run.
	negatedBefore = regexp.MustCompile(`(?i)\b(?:nothing|none(?:\s+of\s+(?:the\s+)?\w+)?|no\s+(?:checks?|tests?|builds?|commands?))\s+(?:(?:that|which)\s+)?(?:(?:i|we)\s+)?$`)
	// noneAfter begins the words after a match that answers it with none.
	noneAfter = regexp.MustCompile(`(?i)^[\s*_]*:[\s*_]*(?:none|n/a|nothing)[*_]*\s*(?:$|[.;,)(])`)
	// exception takes back a negation: "nothing I could not run except ...".
	exception = regexp.MustCompile(`(?i)\b(?:except|but|besides|apart from|other than)\b`)
	// endBold and endCode are a span that ends the text.
	endBold = regexp.MustCompile(`\*\*([^*\n]+)\*\*$`)
	endCode = regexp.MustCompile("`([^`\n]*)`$")
)

// emptyWords name no command, test or check, beside stopWords, gapWords and
// kindWords.
var emptyWords = map[string]bool{
	"read": true, "anything": true, "something": true, "nothing": true, "any": true, "i": true, "we": true,
	"else": true, "here": true, "following": true,
}

// reportNotRun are the things a report, a reply outside its block, says were
// not run, without markdown.
func reportNotRun(report string) []string {
	var out []string
	for line := range strings.SplitSeq(report, "\n") {
		title := heading.MatchString(line) || boldLabel.MatchString(line)
		for _, at := range notRun.FindAllStringIndex(line, -1) {
			m := line[at[0]:at[1]]
			if isCouldNotRun(m) && (title || negated(line[:at[0]], m, line[at[1]:])) {
				continue
			}
			out = append(out, plain(m))
		}
	}
	return out
}

func isCouldNotRun(m string) bool {
	return strings.HasPrefix(strings.ToLower(m), couldNotRun)
}

// negated says whether the words around a match say nothing was left out.
func negated(before, match, after string) bool {
	if noneAfter.MatchString(after) {
		return true
	}
	return negatedBefore.MatchString(before) && !exception.MatchString(match)
}

// namesNothing says whether a report's match is only words naming no check,
// which holds nothing unless the marker or not_run says more.
func namesNothing(m string) bool {
	return isCouldNotRun(m) && !slices.ContainsFunc(rawWords(m), func(w string) bool {
		return !gapWords[w] && !kindWords[w] && !emptyWords[w]
	})
}

// plain is s without markdown at its end, as the operator reads it and a
// gate_may_skip entry is made from it. Marks inside it are kept.
func plain(s string) string {
	s = endCode.ReplaceAllString(endBold.ReplaceAllString(strings.TrimSpace(s), "$1"), "$1")
	return strings.TrimSpace(strings.TrimRight(s, " *`~|"))
}
