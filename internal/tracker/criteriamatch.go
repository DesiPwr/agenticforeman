package tracker

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// quoteForms maps each curly, prime or back quote to its straight form,
// since editors and trackers swap one for the other.
var quoteForms = strings.NewReplacer(
	"‘", "'", "’", "'", "‚", "'", "‛", "'", "′", "'", "`", "'",
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`, "″", `"`,
)

var (
	// mdLink is an inline link or image; its target may hold one pair of
	// parentheses, or sit in angle brackets.
	mdLink   = regexp.MustCompile(`!?\[([^\[\]]*)\]\(\s*(<[^<>]*>|(?:[^()\s]|\([^()\s]*\))*)(?:\s+"[^"]*")?\s*\)`)
	autoLink = regexp.MustCompile(`<((?:https?://|mailto:)[^<>\s]+)>`)
	checkBox = regexp.MustCompile(`^\s*\[[ xX]\]\s+`)
	// strong and emphasis marks count only around words, so a name with
	// underscores or a sum with stars keeps them.
	strong   = regexp.MustCompile(`\*\*([^*]+)\*\*|~~([^~]+)~~`)
	emphasis = regexp.MustCompile(`(^|[^\pL\pN_*\\])(?:\*([^\s*](?:[^*]*[^\s*])?)\*|__([^_]+)__|_([^\s_](?:[^_]*[^\s_])?)_)($|[^\pL\pN_*])`)
	escaped  = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
	// quoteEscape is a quote with however many backslashes: a request or a
	// decision can escape one more than once on its way here.
	quoteEscape = regexp.MustCompile(`\\+(["'])`)
)

// plainCriterion is s as a reader sees it: links as their text, without
// emphasis, code marks, escapes or a check box, with straight quotes and
// single spaces.
func plainCriterion(s string) string {
	s = checkBox.ReplaceAllString(s, "")
	s = mdLink.ReplaceAllString(s, "$1")
	s = autoLink.ReplaceAllString(s, "$1")
	s = strong.ReplaceAllString(s, "$1$2")
	// Twice, since two marked words share the space between them.
	for range 2 {
		s = emphasis.ReplaceAllString(s, "$1$2$3$4$5")
	}
	s = strings.ReplaceAll(s, "`", "")
	s = quoteEscape.ReplaceAllString(s, "$1")
	s = escaped.ReplaceAllString(s, "$1")
	return strings.Join(strings.Fields(quoteForms.Replace(html.UnescapeString(s))), " ")
}

// linkTargets are the places s links to, but for a link shown as its own
// address, which reads the same without it.
func linkTargets(s string) []string {
	var out []string
	for _, m := range mdLink.FindAllStringSubmatch(s, -1) {
		if to := strings.Trim(m[2], "<>"); to != m[1] {
			out = append(out, to)
		}
	}
	return out
}

// SameCriterion reports whether two criteria read the same, formatting set
// aside. Two that both carry links must link to the same places.
func SameCriterion(a, b string) bool {
	if plainCriterion(a) != plainCriterion(b) {
		return false
	}
	la, lb := linkTargets(a), linkTargets(b)
	return len(la) == 0 || len(lb) == 0 || slices.Equal(la, lb)
}

// FindCriterion is the item of items that c quotes, as the ticket has it:
// the one equal to it, else the only one SameCriterion says it is. A c that
// is itself a quoted string, as afm's messages show a criterion, is read
// unquoted when it fits nothing as it stands. None, or a quote that fits
// different items, wraps ErrNoCriterion.
func FindCriterion(items []string, c string) (string, error) {
	want := collapse(c)
	var found []string
	for _, i := range items {
		if collapse(i) == want {
			return i, nil
		}
		if SameCriterion(i, c) && !slices.ContainsFunc(found, func(f string) bool { return sameItem(f, i) }) {
			found = append(found, i)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		if text, err := strconv.Unquote(strings.TrimSpace(c)); err == nil {
			return FindCriterion(items, text)
		}
		return "", fmt.Errorf("%q is not one of the ticket's criteria: %w", c, ErrNoCriterion)
	}
	return "", fmt.Errorf("%q fits %d of the ticket's criteria, so which one is meant is unclear: %w", c, len(found), ErrNoCriterion)
}

// sameItem reports whether two of a ticket's items are one criterion twice:
// they read the same and link to the same places.
func sameItem(a, b string) bool {
	return plainCriterion(a) == plainCriterion(b) && slices.Equal(linkTargets(a), linkTargets(b))
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }
