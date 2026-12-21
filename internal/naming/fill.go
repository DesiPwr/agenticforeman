package naming

import (
	"cmp"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Untitled is the summary of a ticket with no title, so a shape's
// {summary} is never left empty.
const Untitled = "untitled"

// Change is what a ticket's branch changed: its commits' subjects and the
// paths of the files it touched. afm reads a name's type and scope from it.
type Change struct {
	Commits []string
	Files   []string
}

// containers are directories that hold modules rather than being one, so a
// file under internal/naming/ is in module naming, not internal.
var containers = map[string]bool{
	"internal": true, "cmd": true, "src": true, "pkg": true, "lib": true, "libs": true,
	"apps": true, "packages": true, "services": true, "modules": true,
}

// From reads f's type and scope from the change. The scope is the one every
// builder commit names, when they agree, else the top-level module most of
// the changed files are in. The type is the one every commit has, when they
// agree, else test for a change of test files only, else f's own. A change
// that says nothing keeps f's fields.
func (f Fields) From(ch Change) Fields {
	commits := conventionalCommits(ch.Commits)
	if s := commitScope(commits); s != "" {
		f.Scope = s
	} else if s := Scope(ch.Files); s != "" {
		f.Scope = s
	}
	switch t := commitType(commits); {
	case t != "":
		f.Type = t
	case len(ch.Files) > 0 && !slices.ContainsFunc(ch.Files, func(p string) bool { return !isTestFile(p) }):
		f.Type = "test"
	}
	return f
}

// Filled is f with every field set, so no placeholder renders empty: a type
// of feat, a scope of the key's project in lower case, a summary of
// Untitled, with the summary's runs of spaces made one.
func (f Fields) Filled() Fields {
	f.Type = cmp.Or(f.Type, DefaultType)
	f.Scope = cmp.Or(strings.TrimSpace(f.Scope), project(f.Key))
	f.Summary = cmp.Or(strings.Join(strings.Fields(f.Summary), " "), Untitled)
	f.Slug = cmp.Or(Slug(f.Summary), Slug(Untitled))
	return f
}

// rebuilt is f with each field made to fit its shape, for a name that did
// not: an unknown type is feat, a scope with spaces or brackets is slugged,
// or the key's project when nothing is left of it.
func (f Fields) rebuilt() Fields {
	f = f.Filled()
	if !conventionalType.MatchString(f.Type) {
		f.Type = DefaultType
	}
	if !scopeChars.MatchString(f.Scope) {
		f.Scope = cmp.Or(Slug(f.Scope), project(f.Key))
	}
	return f
}

// scopePattern is what a scope afm makes may hold: no spaces or brackets.
const scopePattern = `[A-Za-z0-9._/-]+`

var (
	conventionalType = regexp.MustCompile(`^` + typePattern + `$`)
	scopeChars       = regexp.MustCompile(`^` + scopePattern + `$`)
)

// project is the tracker project a key names, in lower case, such as up for
// the scope of a ticket whose change names none.
func project(key string) string {
	p, _, _ := strings.Cut(key, "-")
	return cmp.Or(Slug(p), "ticket")
}

// Scope is the top-level module most of files are in, the first in name
// order on a tie; empty when every file is at the root.
func Scope(files []string) string {
	counts := map[string]int{}
	for _, f := range files {
		if m := module(f); m != "" {
			counts[m]++
		}
	}
	best := ""
	for _, m := range slices.Sorted(maps.Keys(counts)) {
		if counts[m] > counts[best] {
			best = m
		}
	}
	return best
}

// module is the top-level directory a file is in, or the one inside a
// container directory; empty for a file at the root.
func module(file string) string {
	parts := strings.Split(strings.Trim(path.Clean(file), "/"), "/")
	switch {
	case len(parts) < 2:
		return ""
	case containers[parts[0]] && len(parts) > 2:
		return parts[1]
	}
	return parts[0]
}

// testFile matches the names test files go by: Go's, Python's, and the
// .test. and .spec. of JavaScript and its kin.
var testFile = regexp.MustCompile(`(_test\.[a-z]+|\.(test|spec)\.[a-z]+|^test_.*\.py)$`)

// isTestFile reports whether a changed file is a test: by its name, or by
// being under a tests directory.
func isTestFile(file string) bool {
	if testFile.MatchString(path.Base(file)) {
		return true
	}
	return slices.ContainsFunc(strings.Split(path.Dir(file), "/"), func(d string) bool {
		return d == "test" || d == "tests" || d == "__tests__"
	})
}

// conventionalCommits are the subjects in the "type(scope): summary" shape,
// parsed; a merge commit is git's, not the builder's, so it is left out. A
// subject in no shape makes the commits disagree, so it is kept, empty.
func conventionalCommits(subjects []string) []Fields {
	var out []Fields
	for _, s := range subjects {
		if strings.HasPrefix(s, "Merge ") {
			continue
		}
		f := Fields{}
		if m := conventional.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
			f.Type, f.Scope = m[1], strings.TrimSpace(m[2])
		}
		out = append(out, f)
	}
	return out
}

// commitScope is the scope every commit names, or empty.
func commitScope(commits []Fields) string {
	return agreed(commits, func(f Fields) string { return f.Scope })
}

// commitType is the type every commit has, or empty.
func commitType(commits []Fields) string {
	return agreed(commits, func(f Fields) string { return f.Type })
}

func agreed(commits []Fields, field func(Fields) string) string {
	if len(commits) == 0 {
		return ""
	}
	v := field(commits[0])
	for _, c := range commits[1:] {
		if field(c) != v {
			return ""
		}
	}
	return v
}
