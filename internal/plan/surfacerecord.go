package plan

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// After each merge afm records, for the merged ticket, the surfaces its
// plan said it would produce and the files its pull request changed. The
// next plan of the repo learns from it: a surface claimed and never
// touched holds nobody, and a file changed under no surface becomes a
// surface of its own. A ticket that claimed three surfaces
// and touched one once made another wait about 40 minutes for nothing.

// SurfaceOutcome is one merged ticket's claims against what it changed:
// Touched are the claimed surfaces a changed file lies in, Untouched the
// rest, Unmapped the changed files under no surface of its repo.
type SurfaceOutcome struct {
	Run       int64    `json:"run,omitempty"`
	Repo      string   `json:"repo,omitempty"`
	Ticket    string   `json:"ticket"`
	PR        int      `json:"pr,omitempty"`
	Claimed   []string `json:"claimed"`
	Touched   []string `json:"touched"`
	Untouched []string `json:"untouched"`
	Unmapped  []string `json:"unmapped"`
	Files     []string `json:"files"`
}

// RecordSurfaces is key's record from its plan and the files its pull
// request changed; false when the plan does not hold key. Files every
// ticket appends to are under a surface of their own and count as none.
func RecordSurfaces(p Plan, key string, files []string) (SurfaceOutcome, bool) {
	i := slices.IndexFunc(p.Tickets, func(e Entry) bool { return e.Key == key })
	if i < 0 {
		return SurfaceOutcome{}, false
	}
	e := p.Tickets[i]
	o := SurfaceOutcome{Repo: e.Repo, Ticket: key, Claimed: slices.Clone(e.Produces), Files: slices.Clone(files),
		Touched: []string{}, Untouched: []string{}, Unmapped: []string{}}
	for _, name := range e.Produces {
		s, ok := surfaceIn(p.Surfaces, e.Repo, name)
		if ok && slices.ContainsFunc(files, func(f string) bool { return inPaths(s.Paths, f) }) {
			o.Touched = append(o.Touched, name)
			continue
		}
		o.Untouched = append(o.Untouched, name)
	}
	for _, f := range files {
		if SharedAppendFile(p.SharedAppend, f) {
			continue
		}
		if !slices.ContainsFunc(p.Surfaces, func(s Surface) bool { return sameRepo(s.Repo, e.Repo) && inPaths(s.Paths, f) }) {
			o.Unmapped = append(o.Unmapped, f)
		}
	}
	return o, true
}

// surfaceIn is the surface named name in repo, or in the plan's only repo.
func surfaceIn(surfaces []Surface, repo, name string) (Surface, bool) {
	i := slices.IndexFunc(surfaces, func(s Surface) bool { return s.Name == name && sameRepo(s.Repo, repo) })
	if i < 0 {
		return Surface{}, false
	}
	return surfaces[i], true
}

// sameRepo reports whether two repos may be the same: equal, or either
// empty, as a plan of one repo leaves it.
func sameRepo(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(a, b)
}

// SurfaceAccuracy is how many surface claims the record holds, and how
// many of them the merged pull requests touched.
func SurfaceAccuracy(record []SurfaceOutcome) (made, touched int) {
	for _, o := range record {
		made += len(o.Claimed)
		touched += len(o.Touched)
	}
	return made, touched
}

// LearnSurfaces is surfaces changed by the merged tickets' record: a
// surface claimed and never touched by any of them holds nobody, saying
// who claimed it, and each folder holding a file changed under no surface
// is added as a surface that holds nobody either, so the architect
// classifies the next tickets against it. The surfaces passed are not
// changed.
func LearnSurfaces(surfaces []Surface, record []SurfaceOutcome) []Surface {
	out := slices.Clone(surfaces)
	for i, s := range out {
		out[i] = learnClaims(s, record)
	}
	for _, o := range record {
		for _, f := range o.Unmapped {
			if slices.ContainsFunc(out, func(s Surface) bool { return sameRepo(s.Repo, o.Repo) && inPaths(s.Paths, f) }) {
				continue
			}
			dir := path.Dir(f)
			glob := dir + "/**"
			if dir == "." {
				dir, glob = f, f
			}
			out = append(out, Surface{Name: dir, Paths: []string{glob},
				Learned: fmt.Sprintf("%s changed %s under no surface in run %d", o.Ticket, f, o.Run)})
		}
	}
	return out
}

// learnClaims unholds s when the record claims it and never touched it.
func learnClaims(s Surface, record []SurfaceOutcome) Surface {
	var claimed []string
	for _, o := range record {
		if !sameRepo(o.Repo, s.Repo) || !slices.Contains(o.Claimed, s.Name) {
			continue
		}
		if slices.Contains(o.Touched, s.Name) {
			return s
		}
		claimed = append(claimed, o.Ticket)
	}
	if len(claimed) == 0 || !s.Exclusive() {
		return s
	}
	s.Unheld = true
	s.Learned = fmt.Sprintf("%s claimed it in earlier runs and never touched it, so it holds nobody now", joinAnd(claimed))
	return s
}
