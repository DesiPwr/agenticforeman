package intake

import (
	"regexp"
	"slices"
	"strings"
)

// A footnote says where a requirement came from or which tests cover it. It
// asks for nothing to be built, so it is no clause.
var (
	testReference = regexp.MustCompile("(?i)^`\\(\\s*tests?\\b[^`]*\\)`\\.?$")
	// bareLabel is a footnote label alone on its line, its text below it.
	bareLabel = regexp.MustCompile(`(?i)^(?:\*\*|__)?(source|serves story)(?::(?:\*\*|__)?|(?:\*\*|__):)$`)
	// joinedLabel is a bare label an earlier read joined to the text below
	// it and kept without a label. Bold only, so a table row under a column
	// named Source is not taken for one.
	joinedLabel = regexp.MustCompile(`(?i)^(?:\*\*|__)(source|serves story)(?::(?:\*\*|__)|(?:\*\*|__):)\s`)
)

// Footnote says whether a clause is one: labelled Source or Serves story, or
// only a test reference.
func Footnote(c Clause) bool {
	return strings.EqualFold(c.Label, "source") || strings.EqualFold(c.Label, "serves story") ||
		testReference.MatchString(c.Text) || (c.Label == "" && joinedLabel.MatchString(c.Text))
}

// requirementClauses is cs without its footnotes, which a version taken in
// by an earlier read may hold.
func requirementClauses(cs []Clause) []Clause {
	return slices.DeleteFunc(slices.Clone(cs), Footnote)
}
