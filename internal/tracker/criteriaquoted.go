package tracker

import (
	"slices"
	"strings"
	"unicode"
)

// FindQuoted is FindCriterion for a quote retyped from memory, as an asker's
// often is: when nothing reads the same, the only item that does once case
// and punctuation are set aside too.
func FindQuoted(items []string, c string) (string, error) {
	found, err := FindCriterion(items, c)
	if err == nil {
		return found, nil
	}
	var loose []string
	for _, i := range items {
		if sameWords(i, c) && !slices.ContainsFunc(loose, func(l string) bool { return sameItem(l, i) }) {
			loose = append(loose, i)
		}
	}
	if len(loose) != 1 {
		return "", err
	}
	return loose[0], nil
}

// sameWords reports whether two criteria have the same words in order, and
// link to the same places when both carry links.
func sameWords(a, b string) bool {
	words := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(plainCriterion(s)), func(r rune) bool {
			return r <= unicode.MaxASCII && !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
	}
	la, lb := linkTargets(a), linkTargets(b)
	return slices.Equal(words(a), words(b)) && (len(la) == 0 || len(lb) == 0 || slices.Equal(la, lb))
}
