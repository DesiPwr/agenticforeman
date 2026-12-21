package plan

import (
	"slices"
	"strings"
	"testing"
)

// run12 is a plan where XY-4850 was planned to produce three
// surfaces and its pull request touched one of them, plus a file under
// none.
func run12() Plan {
	p := Derive([]Surface{
		{Name: "routes", Paths: []string{"src/routes/**"}, Design: true},
		{Name: "api-client", Paths: []string{"src/api/**"}, Design: true},
		{Name: "theme", Paths: []string{"src/theme/**"}, Design: true},
	}, []Ticket{
		{Key: "XY-4850", Repo: "o/web", Produces: []string{"routes", "api-client", "theme"}},
	}, nil)
	p.SharedAppend = []string{"CHANGELOG.md"}
	return p
}

// After a merge afm records, for the ticket, the surfaces it was planned
// to produce, which its pull request touched, which it did not, and the
// files it changed under no surface.
func TestRecordSurfacesComparesTheClaimsWithTheFilesChanged(t *testing.T) {
	t.Parallel()
	o, ok := RecordSurfaces(run12(), "XY-4850", []string{"src/routes/a.ts", "src/hooks/useX.ts", "CHANGELOG.md"})
	if !ok {
		t.Fatal("no record for a planned ticket")
	}
	if !slices.Equal(o.Claimed, []string{"routes", "api-client", "theme"}) || !slices.Equal(o.Touched, []string{"routes"}) ||
		!slices.Equal(o.Untouched, []string{"api-client", "theme"}) || !slices.Equal(o.Unmapped, []string{"src/hooks/useX.ts"}) || o.Repo != "o/web" {
		t.Errorf("record = %+v", o)
	}
	if _, ok := RecordSurfaces(run12(), "XY-9999", []string{"x"}); ok {
		t.Error("a ticket the plan does not hold was recorded")
	}
	made, touched := SurfaceAccuracy([]SurfaceOutcome{o, {Claimed: []string{"a"}, Touched: []string{"a"}}})
	if made != 4 || touched != 2 {
		t.Errorf("accuracy = %d of %d, want 2 of 4", touched, made)
	}
}

// A surface claimed in earlier runs and never touched holds nobody in the
// next plan, and a file changed under no surface becomes one, so the
// architect classifies tickets against it; a surface touched once keeps
// its hold.
func TestLearnSurfacesFromTheRecord(t *testing.T) {
	t.Parallel()
	record := []SurfaceOutcome{
		{Run: 12, Ticket: "XY-4850", Claimed: []string{"routes", "api-client", "theme"}, Touched: []string{"routes"},
			Untouched: []string{"api-client", "theme"}, Unmapped: []string{"src/hooks/useX.ts"}},
		{Run: 13, Ticket: "XY-4851", Claimed: []string{"theme"}, Touched: []string{"theme"}},
	}
	got := LearnSurfaces(run12().Surfaces, record)
	by := map[string]Surface{}
	for _, s := range got {
		by[s.Name] = s
	}
	if s := by["api-client"]; !s.Unheld || !strings.Contains(s.Learned, "XY-4850") || s.Exclusive() {
		t.Errorf("api-client = %+v, want it to hold nobody, saying who claimed it", s)
	}
	if s := by["theme"]; s.Unheld || !s.Exclusive() {
		t.Errorf("theme = %+v, want its hold kept: XY-4851 touched it", s)
	}
	if s, ok := by["src/hooks"]; !ok || !slices.Equal(s.Paths, []string{"src/hooks/**"}) || s.Design || !strings.Contains(s.Learned, "under no surface") {
		t.Errorf("src/hooks = %+v (%v), want a learned surface for the unmapped file", s, ok)
	}
	if run12().Surfaces[1].Unheld {
		t.Error("the surfaces passed in were changed")
	}
}
