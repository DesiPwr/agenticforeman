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
	// noneAside answers it in brackets, as in "could not run (none)". It
	// is matched on what follows "could not run", so a bracket after a name
	// is not one.
	noneAside = regexp.MustCompile(`(?i)^[\s*_:]*[(\[]\s*(?:none|n/a|nothing)\s*\.?[)\]][*_:]*\s*(?:$|[.;,])`)
	// exception takes back a negation: "nothing I could not run except ...".
	exception = regexp.MustCompile(`(?i)\b(?:except|but|besides|apart from|other than)\b`)
	// endBold and endCode are a span that ends the text.
	endBold = regexp.MustCompile(`\*\*([^*\n]+)\*\*$`)
	endCode = regexp.MustCompile("`([^`\n]*)`$")
	// endUnder is underscore emphasis that ends the text, and looseUnder
	// underscores left on a last word that has no others, so not a name.
	endUnder   = regexp.MustCompile(`(^|\s)(?:__([^_\s](?:[^\n]*?[^_\s])?)__|_([^_\s](?:[^_\n]*[^_\s])?)_)$`)
	looseUnder = regexp.MustCompile(`(^|\s)([^\s_]+)_+$`)
)

// sentenceEnd ends a sentence; the dot in a file name or path does not.
var sentenceEnd = regexp.MustCompile(`[.!?](?:\s|$)`)

// emptyWords name no command, test or check, beside stopWords and gapWords.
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
			if m, ok := notRunItem(line, at, title); ok {
				out = append(out, plain(m))
			}
		}
	}
	return out
}

// notRunItem is what the match of notRun at at in line says was not run, or
// false when it says no such thing.
func notRunItem(line string, at []int, title bool) (string, bool) {
	before, m, after := line[:at[0]], line[at[0]:at[1]], line[at[1]:]
	if !isCouldNotRun(m) {
		return m, true
	}
	subject := namedSubject(before)
	if negated(before, m, after) || title && subject == "" && namesNothing(sentence(line[at[0]:])) {
		return "", false
	}
	// notRun cuts at a colon or a dot, so a match naming nothing is read
	// on to the end of its sentence, after any subject naming it.
	if namesNothing(m) {
		m = subject + sentence(line[at[0]:])
	}
	return m, true
}

func isCouldNotRun(m string) bool {
	return strings.HasPrefix(strings.ToLower(m), couldNotRun)
}

// sentence is s up to where its first sentence ends.
func sentence(s string) string {
	if end := sentenceEnd.FindStringIndex(s); end != nil {
		return s[:end[0]]
	}
	return s
}

// negated says whether the words around a match say nothing was left out.
func negated(before, match, after string) bool {
	rest := (match + after)[len(couldNotRun):]
	if noneAfter.MatchString(after) || noneAside.MatchString(filler.ReplaceAllString(rest, " ")) {
		return true
	}
	return negatedBefore.MatchString(before) && !exception.MatchString(match)
}

// namesNothing says whether a "could not run" item is only words naming no
// check, which holds nothing unless the marker or not_run says more. Words
// for a kind of check, such as "checks" or "suite", name one.
func namesNothing(m string) bool {
	return isCouldNotRun(m) && !slices.ContainsFunc(rawWords(filler.ReplaceAllString(m, " ")), func(w string) bool {
		return !gapWords[w] && !emptyWords[w]
	})
}

// plain is s without markdown at its end, as the operator reads it and a
// gate_may_skip entry is made from it. Marks inside it are kept.
func plain(s string) string {
	s = endBold.ReplaceAllString(strings.TrimSpace(s), "$1")
	s = endUnder.ReplaceAllString(s, "$1$2$3")
	// What a code span holds is a name, so its underscores are kept.
	if endCode.MatchString(s) {
		s = endCode.ReplaceAllString(s, "$1")
	} else {
		s = looseUnder.ReplaceAllString(strings.TrimRight(s, " *`~|:"), "$1$2")
	}
	return strings.TrimSpace(strings.TrimRight(s, " *`~|:"))
}
