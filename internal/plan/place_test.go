package plan

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// placeQuestion is what a placing turn's question starts with.
const placeQuestion = "Which of the run's repos is"

// placeRun is a run of o/api, which has the convoy enrichorder module, and
// o/web, which has the pages; both have a shared docs folder.
type placeRun struct {
	st       *store.Store
	runID    int64
	api, web string
	rt       *routeRunner
}

func newPlaceRun(t *testing.T, place string) *placeRun {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "FLEET", StartedBy: "naresh", State: store.RunPlanned, Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	pr := &placeRun{st: st, runID: r.ID, api: t.TempDir(), web: t.TempDir()}
	writeText(t, filepath.Join(pr.api, "convoy", "internal", "modules", "enrichorder", "enrich.go"), "package enrichorder\n")
	writeText(t, filepath.Join(pr.api, "docs", "fleet.md"), "fleet\n")
	writeText(t, filepath.Join(pr.web, "src", "pages", "fleet.tsx"), "export {}\n")
	writeText(t, filepath.Join(pr.web, "docs", "fleet.md"), "fleet\n")
	gitRepo(t, pr.api)
	gitRepo(t, pr.web)
	pr.rt = &routeRunner{reply: func(req runtime.Request) string {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, placeQuestion):
			return place
		case strings.Contains(q, surfacesQuestion):
			return `{"surfaces": [], "reason": "r"}`
		case strings.Contains(q, "How does"):
			return `{"choices": {"size": "S"}, "builds_on": [], "reason": "r"}`
		}
		return "no reply scripted"
	}}
	return pr
}

func (pr *placeRun) planner(t *testing.T) *Planner {
	t.Helper()
	arch, err := NewArchitect(pr.rt, pr.st, ArchitectConfig{RunID: pr.runID, Dir: pr.api, AddDirs: []string{pr.web}, Owner: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := NewPlanner(arch, pr.st, PlannerConfig{RunID: pr.runID, Epic: "FLEET", Repo: pr.api, GitHubRepo: "o/api",
		OtherRepos: []Repo{{GitHubRepo: "o/web", Dir: pr.web}}})
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

func (pr *placeRun) plan(t *testing.T, tickets ...Ticket) Plan {
	t.Helper()
	p, err := pr.planner(t).Plan(context.Background(), tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return p
}

func (pr *placeRun) placingTurns() []string {
	var out []string
	for _, req := range pr.rt.reqs {
		if q := questionOf(req.Prompt); strings.Contains(q, placeQuestion) {
			out = append(out, req.Prompt)
		}
	}
	return out
}

// XY-3770 names convoy code, which only one repo
// has, and was refused for want of a Repo: line.
func TestATicketNamingPathsIsPlacedInTheRepoThatHasThem(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, "no reply scripted")
	p := pr.plan(t, Ticket{Key: "XY-3770", Title: "Enrich fleet records",
		Description: "Change `convoy/internal/modules/enrichorder/` so each record carries its fleet."})
	e, ok := p.Ticket("XY-3770")
	if !ok {
		t.Fatalf("XY-3770 is not planned: held %+v", p.HeldTickets)
	}
	if e.Repo != "o/api" {
		t.Errorf("XY-3770 repo = %q, want o/api", e.Repo)
	}
	if !strings.Contains(e.RepoWhy, "convoy/internal/modules/enrichorder") || !strings.Contains(e.RepoWhy, "only o/api has") {
		t.Errorf("XY-3770 repo why = %q, want it to name the path and the one repo that has it", e.RepoWhy)
	}
	if turns := pr.placingTurns(); len(turns) != 0 {
		t.Errorf("asked the architect to place a ticket the repos settle:\n%s", turns[0])
	}
}

// A path both repos have says nothing, so the architect decides, told what
// each repo has.
func TestTheArchitectPlacesATicketThePathsDoNotSettle(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "it is a page, and only o/web has pages"}`)
	p := pr.plan(t, Ticket{Key: "W-1", Title: "Show the fleet page", Description: "Update docs/fleet.md and show the fleet."})
	e, ok := p.Ticket("W-1")
	if !ok || e.Repo != "o/web" || e.RepoWhy != "it is a page, and only o/web has pages" {
		t.Fatalf("W-1 = %+v (planned %v), want it in o/web with the architect's reason", e, ok)
	}
	turns := pr.placingTurns()
	if len(turns) != 1 {
		t.Fatalf("placing turns = %d, want 1", len(turns))
	}
	for _, want := range []string{"Show the fleet page", "docs/fleet.md", "o/api: " + pr.api, "o/web: " + pr.web, "both o/api and o/web have it"} {
		if !strings.Contains(turns[0], want) {
			t.Errorf("placing turn does not say %q:\n%s", want, turns[0])
		}
	}
}

// A ticket the architect cannot place with confidence is put to a person,
// with the repos as options and its recommendation, holding only it.
func TestAnAmbiguousTicketAsksAPersonAndHoldsOnlyIt(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, `{"choices": {"repo": "o/api", "confidence": "unsure"}, "reason": "it reads like the API, but names nothing either repo has"}`)
	p := pr.plan(t,
		Ticket{Key: "X-1", Title: "Tidy fleet things", Description: "Make the fleet better."},
		Ticket{Key: "W-2", Title: "Fleet page", Repo: "o/web", RepoWhy: "its Repo: line"})
	if _, ok := p.Ticket("X-1"); ok {
		t.Fatal("X-1 was planned, want it held for a person")
	}
	why, held := p.Held("X-1")
	if !held || !strings.Contains(why, "which repo") || !strings.Contains(why, "o/api") {
		t.Errorf("X-1 held = %v (%q), want held, asking which repo and naming the recommendation", held, why)
	}
	if e, ok := p.Ticket("W-2"); !ok || e.Repo != "o/web" {
		t.Errorf("W-2 = %+v (planned %v), want it planned in o/web as usual", e, ok)
	}
	ds, err := pr.st.TicketPersonDecisions(context.Background(), "X-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("person decisions = %+v, want one", ds)
	}
	d := ds[0]
	if !slices.Equal(d.Options, []string{"o/api", "o/web"}) || d.Recommended != 1 || !slices.Equal(d.Hold, []string{"X-1"}) ||
		!slices.Equal(d.Tickets, []string{"X-1"}) || !strings.Contains(d.Reason, "names nothing") || !strings.Contains(d.Question, "X-1") {
		t.Errorf("decision = %+v, want the repos as options, o/api recommended with its reason, holding X-1 alone", d)
	}
}

// A Repo: line, or a repo a person set, wins over what the ticket names.
func TestATicketsOwnRepoWinsOverWhatItNames(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, "no reply scripted")
	p := pr.plan(t, Ticket{Key: "W-3", Title: "Show enriched fleets", Repo: "o/web", RepoWhy: "its Repo: line",
		Description: "Repo: o/web\nShow what convoy/internal/modules/enrichorder adds."})
	if e, ok := p.Ticket("W-3"); !ok || e.Repo != "o/web" || e.RepoWhy != "its Repo: line" {
		t.Errorf("W-3 = %+v (planned %v), want it kept in o/web by its Repo: line", e, ok)
	}
	if turns := pr.placingTurns(); len(turns) != 0 {
		t.Errorf("asked the architect to place a ticket with a Repo: line:\n%s", turns[0])
	}
}

func TestNamedPaths(t *testing.T) {
	t.Parallel()
	got := namedPaths("Change `convoy/internal/modules/enrichorder/`, see https://x.io/a/b and (src/pages/*.tsx).")
	want := []string{"convoy/internal/modules/enrichorder", "src/pages"}
	if !slices.Equal(got, want) {
		t.Errorf("namedPaths = %q, want %q", got, want)
	}
}

// Each ticket placed is a ticket_routed event naming its repo and why, and
// its plan_ticket progress carries both, so a UI following GET /events sees
// where each ticket goes as it is planned.
func TestEachTicketRoutedIsAnEventWithItsRepoAndWhy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr := newPlaceRun(t, `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "it is a page, and only o/web has pages"}`)
	pr.plan(t, Ticket{Key: "XY-3770", Title: "Enrich fleet records", Description: "Change `convoy/internal/modules/enrichorder/`."},
		Ticket{Key: "W-1", Title: "Show the fleet page", Description: "Update docs/fleet.md."})
	for _, c := range []struct{ key, repo, why string }{
		{"XY-3770", "o/api", "only o/api has"},
		{"W-1", "o/web", "only o/web has pages"},
	} {
		evs, err := pr.st.ListSubjectEvents(ctx, pr.runID, c.key, EventTicketRouted)
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) != 1 || !strings.Contains(evs[0].Body, `"repo":"`+c.repo+`"`) || !strings.Contains(evs[0].Body, c.why) {
			t.Errorf("%s routed events = %+v, want one naming %s and why", c.key, evs, c.repo)
		}
	}
	prog, err := ReadProgress(ctx, pr.st, pr.runID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Planned{}
	for _, tk := range prog.Tickets {
		got[tk.Key] = tk
	}
	if w := got["W-1"]; w.Repo != "o/web" || w.RepoWhy != "it is a page, and only o/web has pages" {
		t.Errorf("W-1 progress = %+v, want its repo and why", w)
	}
	if u := got["XY-3770"]; u.Repo != "o/api" || !strings.Contains(u.RepoWhy, "only o/api has") {
		t.Errorf("XY-3770 progress = %+v, want its repo and why", u)
	}
}
