package tracker

import (
	"regexp"
	"slices"
	"strings"
)

var (
	criteriaHeading = regexp.MustCompile(`(?i)^#{1,6}\s+acceptance criteria\s*:?\s*$`)
	listItem        = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+\S`)
	anyHeading      = regexp.MustCompile(`^#{1,6}\s`)
	listMark        = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
)

// HasCriteria reports whether a ticket description has an "Acceptance
// criteria" heading with a list item as the first non-blank line under it.
// Criteria that cannot be found are treated as absent, so the ticket is held
// for a person rather than built against nothing.
func HasCriteria(desc string) bool {
	lines := strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !criteriaHeading.MatchString(strings.TrimSpace(line)) {
			continue
		}
		if firstItemFollows(lines[i+1:]) {
			return true
		}
	}
	return false
}

func firstItemFollows(lines []string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		return listItem.MatchString(line)
	}
	return false
}

// Criteria returns the Acceptance criteria section of a description, from
// the line under the heading up to the next heading, trimmed. It returns ""
// when HasCriteria would report false.
func Criteria(desc string) string {
	lines := strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !criteriaHeading.MatchString(strings.TrimSpace(line)) || !firstItemFollows(lines[i+1:]) {
			continue
		}
		var section []string
		for _, l := range lines[i+1:] {
			if anyHeading.MatchString(l) {
				break
			}
			section = append(section, l)
		}
		return strings.TrimSpace(strings.Join(section, "\n"))
	}
	return ""
}

// CriteriaItems are the items of a description's Acceptance criteria, each
// on one line; none when HasCriteria would report false.
func CriteriaItems(desc string) []string { return items(Criteria(desc)) }

// SectionItems are the items of a criteria section as Criteria returns
// it, each on one line.
func SectionItems(section string) []string { return items(section) }

var requirementsHeading = regexp.MustCompile(`(?i)^#{1,6}\s+requirements\b`)

// RecoverCriteria are a description's criteria as best they can be found:
// its Acceptance criteria when it has them, else the list items anywhere
// else in it but under a Requirements heading, which lists what the ticket
// carries rather than what it must do. A person confirms recovered ones.
func RecoverCriteria(desc string) []string {
	if HasCriteria(desc) {
		return CriteriaItems(desc)
	}
	var out []string
	skip := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		switch {
		case anyHeading.MatchString(line):
			skip = requirementsHeading.MatchString(strings.TrimSpace(line))
		case !skip && listItem.MatchString(line):
			out = append(out, strings.TrimSpace(listMark.ReplaceAllString(strings.Join(strings.Fields(line), " "), "")))
		}
	}
	return out
}

// ReplaceCriteria returns desc with its Acceptance criteria section, up to
// the next heading, replaced by criteria, keeping everything around it. A
// description with no such heading gets one at its end.
func ReplaceCriteria(desc, criteria string) string {
	criteria = strings.TrimSpace(criteria)
	lines := strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !criteriaHeading.MatchString(strings.TrimSpace(line)) {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if anyHeading.MatchString(lines[j]) {
				end = j
				break
			}
		}
		out := strings.Join(lines[:i+1], "\n") + "\n\n" + criteria + "\n"
		if end < len(lines) {
			out += "\n" + strings.Join(lines[end:], "\n")
		}
		return out
	}
	return strings.TrimRight(desc, "\n") + "\n\n## Acceptance criteria\n\n" + criteria + "\n"
}

// Narrative is desc without its Acceptance criteria and Requirements
// sections, each heading and all up to the next heading: the rest of the
// ticket, as drafting or a person wrote it.
func Narrative(desc string) string {
	var out []string
	skip := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		if anyHeading.MatchString(line) {
			t := strings.TrimSpace(line)
			skip = criteriaHeading.MatchString(t) || requirementsHeading.MatchString(t)
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// WithoutCriteria returns desc with its Acceptance criteria section, heading
// and all up to the next heading, taken out, keeping everything around it.
func WithoutCriteria(desc string) string {
	lines := strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if !criteriaHeading.MatchString(strings.TrimSpace(line)) || !firstItemFollows(lines[i+1:]) {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if anyHeading.MatchString(lines[j]) {
				end = j
				break
			}
		}
		return strings.TrimSpace(strings.Join(slices.Concat(lines[:i], lines[end:]), "\n"))
	}
	return strings.TrimSpace(desc)
}

// AddsNothing reports whether every criterion in criteria is already one of
// old's, word for word once list marks and wrapping are set aside: the new
// criteria only drop or reorder, so work that met the old ones meets them.
func AddsNothing(old, criteria string) bool {
	had := map[string]bool{}
	for _, c := range items(old) {
		had[c] = true
	}
	for _, c := range items(criteria) {
		if !had[c] {
			return false
		}
	}
	return true
}

// items are a criteria list's items, each on one line with single spaces.
func items(list string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(list, "\r\n", "\n"), "\n") {
		text := strings.Join(strings.Fields(line), " ")
		switch {
		case text == "":
		case listItem.MatchString(line):
			out = append(out, strings.TrimSpace(listMark.ReplaceAllString(text, "")))
		case len(out) > 0:
			out[len(out)-1] += " " + text
		default:
			out = append(out, text)
		}
	}
	return out
}
