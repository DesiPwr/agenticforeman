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
	// filler are words beside a match that say how, where or why rather than
	// what, as in "could not run or verify" and "could not run, and why". A
	// verb counts only when joined on, as it can also name a command.
	filler = regexp.MustCompile(`(?i)\b(?:(?:or|and|not)\s+(?:read|verify|verified|check|confirm|confirmed)|` +
		`(?:in|from)\s+(?:this|my)\s+[\w-]+|(?:and|or)\s+(?:the\s+)?reasons?|why|locally)\b`)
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

// genericWords say who did not run something, or how many or which of an
// unnamed lot, so a subject made only of them names nothing.
var genericWords = map[string]bool{
	"some": true, "all": true, "any": true, "each": true, "every": true, "other": true, "these": true, "those": true,
	"few": true, "several": true, "here": true, "following": true, "anything": true, "everything": true,
	"nothing": true, "something": true, "what": true, "things": true, "why": true, "how": true, "where": true,
	"which": true, "i": true, "we": true, "they": true, "you": true, "reviewer": true, "review": true,
	"agent": true, "skill": true, "session": true, "gate": true, "check": true, "checks": true, "test": true,
	"tests": true,
}

// namesSubject says whether a word of a subject names what did not run.
func namesSubject(w string) bool {
	return !genericWords[w] && !gapWords[w] && !strings.HasSuffix(w, "ly")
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
	if !slices.ContainsFunc(rawWords(before), namesSubject) {
		return ""
	}
	return strings.ReplaceAll(before, "**", "")
}
