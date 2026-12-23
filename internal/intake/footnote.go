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
	// leadingMarks are what an earlier read could join in front of a
	// footnote's sentence: its bare label, or a test reference.
	leadingMarks = regexp.MustCompile("(?i)^(?:(?:\\*\\*|__)?(?:source|serves story)(?::(?:\\*\\*|__)?|(?:\\*\\*|__):)" +
		"|`\\(\\s*tests?\\b[^`]*\\)`\\.?)(?:\\s+|$)")
	itemLetter = regexp.MustCompile(`\.[a-z]$`)
)

// Footnote says whether a clause is one: labelled Source or Serves story, or
// only a test reference.
func Footnote(c Clause) bool {
	return strings.EqualFold(c.Label, "source") || strings.EqualFold(c.Label, "serves story") ||
		testReference.MatchString(c.Text)
}

// requirementClauses is cs without its footnotes, which a version taken in
// by an earlier read may hold.
func requirementClauses(cs []Clause) []Clause {
	return slices.DeleteFunc(slices.Clone(cs), Footnote)
}

// PartFootnotes parts the clauses kept of a version into requirements and
// footnotes. An earlier read joined a label alone on its line to the text
// below it and kept that without a label, so again, the same text read now,
// tells which those were: a clause it no longer makes, holding nothing but
// footnote sentences.
func PartFootnotes(kept []Clause, again Document) (requirements, footnotes []Clause) {
	key := func(c Clause) Clause { c.Sentence = 0; return c }
	still := map[Clause]int{}
	for _, c := range again.Clauses {
		still[key(c)]++
	}
	// A bare label now ends a lettered item an earlier read carried it in,
	// so sentences are looked up by requirement without the item's letter.
	dropped := map[string][]string{}
	for _, c := range again.Footnotes {
		req := itemLetter.ReplaceAllString(c.Requirement, "")
		dropped[req] = append(dropped[req], c.Text)
	}
	for _, c := range kept {
		switch {
		case Footnote(c):
			footnotes = append(footnotes, c)
		case still[key(c)] > 0:
			still[key(c)]--
			requirements = append(requirements, c)
		case c.Label == "" && onlyFootnotes(c.Text, dropped[itemLetter.ReplaceAllString(c.Requirement, "")]):
			footnotes = append(footnotes, c)
		default:
			requirements = append(requirements, c)
		}
	}
	return requirements, footnotes
}

// onlyFootnotes says whether text is used up by footnote labels, test
// references and the footnote sentences given.
func onlyFootnotes(text string, sentences []string) bool {
	for text != "" {
		rest := leadingMarks.ReplaceAllString(text, "")
		for _, s := range sentences {
			if after, ok := strings.CutPrefix(rest, s); ok && (after == "" || after[0] == ' ') {
				rest = strings.TrimSpace(after)
				break
			}
		}
		if rest == text {
			return false
		}
		text = rest
	}
	return true
}
