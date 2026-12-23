package review

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// A title labels a section, but a reviewer may also write a whole statement
// in bold or as a heading. It is read as a title only when the words around
// "could not run" name nothing that did not run.

var (
	// qualified are words after a match that say where or how rather than
	// what, as in "could not run or verify".
	qualified = regexp.MustCompile(`(?i)^(?:\s+(?:(?:or|and)\s+(?:read|verify|check|confirm)|` +
		`(?:in|from)\s+(?:this|my)\s+[\w-]+|locally))+[\s*_:]*$`)
	// clauseEnd ends the clause before a match's own.
	clauseEnd = regexp.MustCompile(`[.!?]\s|[,;:]`)
	// lead is markup and joining words that begin a clause.
	lead = regexp.MustCompile(`(?i)^(?:[\s*_#>+-]|\d+\.\s|(?:but|and|so|yet|also|however)\b)+`)
)

// listWords begin a subject that lists rather than names what was not run.
var listWords = map[string]bool{
	"anything": true, "everything": true, "nothing": true, "what": true, "things": true,
}

// openWords end the words before a match that leave what was not run to
// follow it: "I", "checks that", "did not and".
var openWords = map[string]bool{
	"i": true, "we": true, "that": true, "which": true, "what": true, "anything": true, "nothing": true,
	"something": true, "and": true, "or": true, "not": true, "also": true,
}

// namedSubject is the clause before a match when it names what could not
// run, as in "the integration tests could not run", and empty otherwise.
func namedSubject(before string) string {
	if ends := clauseEnd.FindAllStringIndex(before, -1); ends != nil {
		before = before[ends[len(ends)-1][1]:]
	}
	before = lead.ReplaceAllString(before, "")
	words := strings.FieldsFunc(strings.ToLower(before), func(r rune) bool { return !unicode.IsLetter(r) })
	words = slices.DeleteFunc(words, func(w string) bool { return w == "the" })
	if len(words) == 0 || listWords[words[0]] {
		return ""
	}
	if last := words[len(words)-1]; openWords[last] || strings.HasSuffix(last, "ly") {
		return ""
	}
	return strings.ReplaceAll(before, "**", "")
}

// namedAfter says whether s, which begins with a match, goes on to name what
// could not run.
func namedAfter(s string) bool {
	s = sentence(s)
	return !namesNothing(s) && !qualified.MatchString(s[len(couldNotRun):])
}
