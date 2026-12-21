package pack

import (
	"fmt"
	"sort"
)

// StringTables reads a small TOML file of [tables] whose values are all
// strings, such as ~/.afm/servers.toml, with the reader pack.toml uses. A
// value of another kind, or an [[array]] of tables, is an error, so a typo
// is never silently ignored.
func StringTables(data string) (map[string]map[string]string, error) {
	doc, err := parseTOML(data)
	if err != nil {
		return nil, err
	}
	for name := range doc.arrays {
		return nil, fmt.Errorf("[[%s]]: want [tables] only", name)
	}
	out := make(map[string]map[string]string, len(doc.tables))
	for _, name := range sortedNames(doc.tables) {
		t := doc.tables[name]
		keys := make(map[string]string, len(t))
		for k, v := range t {
			if v.isList || v.isInt || v.isBool {
				return nil, fmt.Errorf("[%s] key %q: want a string", name, k)
			}
			keys[k] = v.str
		}
		out[name] = keys
	}
	return out, nil
}

// sortedNames orders the tables, so the first error found is the same on
// every read.
func sortedNames(tables map[string]table) []string {
	names := make([]string, 0, len(tables))
	for n := range tables {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
