package plan

import (
	"regexp"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A criterion asking the builder to quote a CI run names CI and asks for
// something to be quoted, pasted, linked or cited.
var (
	mentionsCI = regexp.MustCompile(`(?i)\bci\b`)
	asksQuote  = regexp.MustCompile(`(?i)\b(quot(e|ed|es|ing)|past(e|ed|es|ing)|link(s|ed|ing)?|cit(e|ed|es|ing))\b`)
)

// CIQuotes are the criteria in desc that ask the builder to quote a CI run.
// afm opens the pull request only after QA passes and CI runs on it, so no
// builder can meet one; the plan flags them to be reworded.
func CIQuotes(desc string) []string {
	var out []string
	for _, c := range tracker.CriteriaItems(desc) {
		if mentionsCI.MatchString(c) && asksQuote.MatchString(c) {
			out = append(out, c)
		}
	}
	return out
}
