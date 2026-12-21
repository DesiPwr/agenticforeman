package pack

import (
	"errors"
	"fmt"
	"strings"
)

// value is one TOML value of the kinds pack.toml uses: a string, a list of
// strings, an integer, kept as its digits in str, or true or false, kept as
// written in str.
type value struct {
	str    string
	list   []string
	isList bool
	isInt  bool
	isBool bool
}

// table is one section's keys.
type table map[string]value

// document is a parsed pack.toml: its [tables] by name, and its [[arrays]]
// of tables by name, in file order.
type document struct {
	tables map[string]table
	arrays map[string][]table
}

// parseTOML reads the part of TOML pack.toml needs: comments, [table] and
// [[array]] headers, and keys whose values are strings (basic or literal),
// lists of strings, which may run over several lines, decimal integers, or
// true and false. Anything else is an error naming its line, so a typo is
// never silently ignored.
func parseTOML(data string) (document, error) {
	doc := document{tables: map[string]table{}, arrays: map[string][]table{}}
	var cur table
	lines := strings.Split(data, "\n")
	for i := 0; i < len(lines); i++ {
		n := i + 1
		line := strings.TrimSpace(stripComment(lines[i]))
		// A list may span lines: join until its brackets close.
		for opensList(line) && i+1 < len(lines) {
			i++
			line += " " + strings.TrimSpace(stripComment(lines[i]))
		}
		var err error
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "["):
			cur, err = doc.section(line)
		default:
			err = parseKey(cur, line)
		}
		if err != nil {
			return document{}, fmt.Errorf("line %d: %w", n, err)
		}
	}
	return doc, nil
}

// section starts the [table] or [[array]] entry line names and returns
// its keys, for the lines after it to fill.
func (doc document) section(line string) (table, error) {
	t := table{}
	if inner, ok := strings.CutPrefix(line, "[["); ok {
		name, ok := strings.CutSuffix(inner, "]]")
		if !ok {
			return nil, errors.New("unclosed [[")
		}
		name = strings.TrimSpace(name)
		doc.arrays[name] = append(doc.arrays[name], t)
		return t, nil
	}
	name, ok := strings.CutSuffix(strings.TrimPrefix(line, "["), "]")
	if !ok {
		return nil, errors.New("unclosed [")
	}
	name = strings.TrimSpace(name)
	if _, dup := doc.tables[name]; dup {
		return nil, fmt.Errorf("section [%s] given twice", name)
	}
	doc.tables[name] = t
	return t, nil
}

func parseKey(cur table, line string) error {
	key, raw, ok := strings.Cut(line, "=")
	if !ok {
		return fmt.Errorf("%q is not key = value", line)
	}
	if cur == nil {
		return errors.New("a key outside any section")
	}
	key, raw = strings.TrimSpace(key), strings.TrimSpace(raw)
	if _, dup := cur[key]; dup {
		return fmt.Errorf("key %q given twice", key)
	}
	v, err := parseValue(raw)
	if err != nil {
		return fmt.Errorf("key %q: %w", key, err)
	}
	cur[key] = v
	return nil
}

func parseValue(raw string) (value, error) {
	if inner, ok := strings.CutPrefix(raw, "["); ok {
		inner, ok = strings.CutSuffix(inner, "]")
		if !ok {
			return value{}, errors.New("unclosed list")
		}
		list := []string{}
		for _, item := range splitList(inner) {
			s, err := parseString(item)
			if err != nil {
				return value{}, err
			}
			list = append(list, s)
		}
		return value{list: list, isList: true}, nil
	}
	if isInteger(raw) {
		return value{str: raw, isInt: true}, nil
	}
	if raw == "true" || raw == "false" {
		return value{str: raw, isBool: true}, nil
	}
	s, err := parseString(raw)
	return value{str: s}, err
}

// isInteger reports whether raw is a decimal integer, optionally signed.
func isInteger(raw string) bool {
	digits := strings.TrimPrefix(raw, "-")
	return digits != "" && strings.Trim(digits, "0123456789") == ""
}
