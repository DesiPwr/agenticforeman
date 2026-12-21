package pack

import (
	"fmt"
	"strconv"
	"strings"
)

// splitList splits a list's inside on the commas between its strings.
func splitList(s string) []string {
	var items []string
	var cur strings.Builder
	var q quotes
	for _, r := range s {
		if !q.in(r) && r == ',' {
			items = append(items, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if last := strings.TrimSpace(cur.String()); last != "" {
		items = append(items, last)
	}
	return items
}

// opensList reports whether line is a key whose value is a list not yet
// closed on it. Brackets inside strings are text, so neither a string
// holding "= [" nor one holding "]" is taken for a list's edge.
func opensList(line string) bool {
	if strings.HasPrefix(line, "[") {
		return false // a section header
	}
	_, raw, ok := strings.Cut(line, "=")
	if !ok || !strings.HasPrefix(strings.TrimSpace(raw), "[") {
		return false
	}
	depth := 0
	var q quotes
	for _, r := range raw {
		switch {
		case q.in(r):
		case r == '[':
			depth++
		case r == ']':
			depth--
		}
	}
	return depth > 0
}

// parseString reads a basic ("...", with escapes) or literal ('...', as
// written) string.
func parseString(raw string) (string, error) {
	switch {
	case len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"':
		s, err := strconv.Unquote(raw)
		if err != nil {
			return "", fmt.Errorf("bad string %s", raw)
		}
		return s, nil
	case len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' && !strings.Contains(raw[1:len(raw)-1], "'"):
		return raw[1 : len(raw)-1], nil
	}
	return "", fmt.Errorf("%s is not a quoted string", raw)
}

// stripComment drops a # comment that is not inside a string.
func stripComment(line string) string {
	var q quotes
	for i, r := range line {
		if !q.in(r) && r == '#' {
			return line[:i]
		}
	}
	return line
}

// quotes follows whether a scan is inside a string, so a # or a comma in
// one is text. A backslash escapes the next rune in a basic string only.
type quotes struct {
	quote   rune
	escaped bool
}

// in reports whether r is part of a string, its quotes included.
func (q *quotes) in(r rune) bool {
	switch {
	case q.escaped:
		q.escaped = false
	case q.quote == '"' && r == '\\':
		q.escaped = true
	case q.quote != 0:
		if r == q.quote {
			q.quote = 0
		}
	case r == '"' || r == '\'':
		q.quote = r
	default:
		return false
	}
	return true
}
