package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket holds another back on a surface only when it is shown to change
// it, from the code it will touch: a file under the surface's paths named
// in its criteria, or named by the architect from reading the repo. A guess
// ("most likely") holds nobody: both build at once, and the one that
// merges second is brought up to date with the base first. A
// ticket once waited 40 minutes behind another for a file the other never
// touched.

// filesFormat asks for the files each surface choice in names would change,
// when any is asked for.
func filesFormat(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\nfiles is optional: for each of %s the ticket produces, the repo paths it will change there, "+
		`as {"%s": ["path/to/file"]}, read from its criteria or found by reading the repo. `+
		"Name only files you have seen it must change; leave a surface out when you cannot tell. "+
		"A surface produced with no file under its paths is counted a guess and holds no other ticket back.",
		strings.Join(names, ", "), names[0])
}

// surfaceChoices are the choice names asking how a ticket relates to each
// of surfaces, for which the architect may name the files it changes.
func surfaceChoices(surfaces []Surface) []string {
	out := make([]string, 0, len(surfaces))
	for _, s := range surfaces {
		out = append(out, surfaceChoice(s.Name))
	}
	return out
}

// guessed are the surfaces of own that t produces with no file under their
// paths named in its description or in files, the architect's answer by
// choice name. A contract surface is never a guess: a contract one ticket
// defines and another uses (an API, an event, a schema) is a real
// dependency whether or not any file is named for it. Only a
// file overlap can be guessed.
func guessed(t Ticket, own []Surface, files map[string][]string) []string {
	named := namedPaths(t.Description)
	var out []string
	for _, s := range own {
		if s.Contract != "" || !slices.Contains(t.Produces, s.Name) {
			continue
		}
		shown := slices.Concat(named, files[surfaceChoice(s.Name)])
		if !slices.ContainsFunc(shown, func(f string) bool { return inPaths(s.Paths, f) }) {
			out = append(out, s.Name)
		}
	}
	return out
}

// inPaths reports whether the repo path f lies under one of paths.
func inPaths(paths []string, f string) bool {
	return hub.InSurface(store.Surface{Paths: paths}, strings.TrimPrefix(f, "./"))
}

// SurfacePaths are the paths of the plan's surface shown, as a run shows a
// surface: repo:name in a run of several repos, the name alone in one. A
// surface the plan does not name has none.
func (p Plan) SurfacePaths(shown string) ([]string, bool) {
	repo, name, ok := strings.Cut(shown, ":")
	if !ok || !strings.Contains(repo, "/") {
		repo, name = "", shown
	}
	i := slices.IndexFunc(p.Surfaces, func(s Surface) bool { return s.Name == name && (repo == "" || s.Repo == repo) })
	if i < 0 || len(p.Surfaces[i].Paths) == 0 {
		return nil, false
	}
	return p.Surfaces[i].Paths, true
}

// Untouched reports whether files, a pull request's changed files, leave
// the plan's surface shown alone. A surface whose paths the plan does not
// know is not reported untouched.
func (p Plan) Untouched(shown string, files []string) bool {
	paths, ok := p.SurfacePaths(shown)
	return ok && !slices.ContainsFunc(files, func(f string) bool { return inPaths(paths, f) })
}
