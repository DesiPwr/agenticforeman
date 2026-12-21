package tracker

import (
	"slices"
	"strings"
	"unicode"
)

// closedWords are tracker statuses that close a ticket, as letters only in
// lower case, so "WONT DO" and "Won't Do" are one.
var closedWords = []string{"done", "closed", "cancelled", "canceled", "wontdo", "wontfix", "duplicate"}

// Closed reports whether a tracker status closes a ticket: the pack's done
// status (where a merge moves a ticket, such as Ready for QA), or one of
// the usual done, cancelled or won't do names. A ticket in one is at or
// past where a merge moves it, so afm writes no move back from it.
func Closed(status, done string) bool {
	s := letters(status)
	return s != "" && (s == letters(done) || slices.Contains(closedWords, s))
}

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}
