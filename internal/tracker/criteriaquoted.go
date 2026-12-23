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

// MayHave reports whether any item could be the criterion c quotes, one or
// several: what must be false before c counts as gone from a ticket, where
// a quote FindQuoted cannot settle must not read as removed.
func MayHave(items []string, c string) bool {
	return slices.ContainsFunc(items, func(i string) bool { return sameWords(i, c) })
}

// symbols carry meaning, unlike punctuation: "< 5s" is not "> 5s".
const symbols = "<>=+%$#&|^~@*\\"

// spaced sets each symbol apart as a word of its own, so it counts however
// it was spaced.
var spaced = func() *strings.Replacer {
	pairs := []string{"!=", " ≠ "}
	for _, r := range symbols {
		pairs = append(pairs, string(r), " "+string(r)+" ")
	}
	return strings.NewReplacer(pairs...)
}()

// sameWords reports whether two criteria have the same words and symbols in
// order, and link to the same places when both carry links.
func sameWords(a, b string) bool {
	words := func(s string) []string {
		return strings.FieldsFunc(spaced.Replace(strings.ToLower(plainCriterion(s))), func(r rune) bool {
			return r <= unicode.MaxASCII && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(symbols, r)
		})
	}
	la, lb := linkTargets(a), linkTargets(b)
	return slices.Equal(words(a), words(b)) && (len(la) == 0 || len(lb) == 0 || slices.Equal(la, lb))
}
