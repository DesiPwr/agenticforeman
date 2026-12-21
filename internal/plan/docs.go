package plan

import (
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// docNames are the files with no extension that are documentation in any
// folder, matched whole: changelog.go is code.
var docNames = []string{"readme", "changelog", "contributing"}

// docExts are the extensions of documentation files in any folder: prose
// (README.md, CLAUDE.md), and Postman collections and environments, which
// describe an API for people.
var docExts = []string{".md", ".mdx", ".rst", ".adoc", ".postman_collection.json", ".postman_environment.json"}

// docDirs are the top-level folders whose every file is documentation. Only
// at the top: internal/docs or cmd/doc is as likely a package of code.
var docDirs = []string{"docs", "doc", "postman", "design-docs"}

// DocsOnly reports whether every one of paths is documentation: design docs,
// READMEs, CLAUDE.md, Postman collections and the folders that keep them.
// No paths is not documentation, as nothing says what the surface holds.
func DocsOnly(paths []string) bool {
	return len(paths) > 0 && !slices.ContainsFunc(paths, func(p string) bool { return !docPath(p) })
}

// docPath reports whether one path or glob is documentation.
func docPath(p string) bool {
	p = strings.ToLower(strings.TrimPrefix(p, "./"))
	parts := strings.Split(p, "/")
	if len(parts) > 1 && slices.Contains(docDirs, parts[0]) {
		return true
	}
	// A glob of a whole folder ("docs/**") is documentation only by its
	// folder, checked above.
	base := parts[len(parts)-1]
	return slices.Contains(docNames, base) || slices.ContainsFunc(docExts, func(e string) bool { return strings.HasSuffix(base, e) })
}

// storedSurface is s as run runID's store keeps it: a surface that is not
// held alone is kept additive, so a lease on documentation never makes
// another ticket's grant or claim wait.
func storedSurface(runID int64, s Surface) store.Surface {
	return store.Surface{RunID: runID, Repo: s.Repo, Name: s.Name, Paths: s.Paths, Contract: s.Contract, Owner: s.Owner, Additive: !s.Exclusive()}
}

// Exclusive reports whether the surface allows one lease holder at a time, so
// its producers never build at once. Only a design does: two tickets that
// each change a contract, schema or migration order the other relies on. Two
// that only share its files build at once, and the second to merge is brought
// up to date with the base, its builder resolving any conflict. An additive
// surface never holds, nor does documentation, a shared-append file, or a
// design whose holds an earlier run showed never paid off.
func (s Surface) Exclusive() bool {
	return !s.Shared() && s.IsDesign() && !s.Unheld
}

// Shared reports whether several tickets only add to the surface: an
// additive one, documentation, or a file every ticket appends to. Its
// producers write no contract another ticket waits for.
func (s Surface) Shared() bool {
	return s.Additive || s.IsDocs() || s.SharedAppend
}

// IsDesign reports whether the surface is a design other tickets rely on:
// marked so, given a contract, or the migrations the DB agent owns, whose
// order every migration relies on.
func (s Surface) IsDesign() bool {
	return s.Design || s.Contract != "" || s.Owner == hub.RoleDB
}

// MarkSharedAppend marks each of surfaces whose every path the globs name
// as a file every ticket appends to; the surfaces passed are not changed.
func MarkSharedAppend(surfaces []Surface, globs []string) []Surface {
	out := slices.Clone(surfaces)
	if len(globs) == 0 {
		return out
	}
	for i, s := range out {
		if len(s.Paths) > 0 && !slices.ContainsFunc(s.Paths, func(p string) bool { return !SharedAppendFile(globs, p) }) {
			out[i].SharedAppend = true
		}
	}
	return out
}

// SharedAppendFile reports whether file, a path or a surface's glob, is
// one the globs name as a file every ticket appends to.
func SharedAppendFile(globs []string, file string) bool {
	return len(globs) > 0 && inPaths(globs, file)
}

// IsDocs reports whether the surface is documentation: marked docs in its
// map, or every path documentation.
func (s Surface) IsDocs() bool {
	return s.Docs || DocsOnly(s.Paths)
}
