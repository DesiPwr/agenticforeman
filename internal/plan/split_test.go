package plan

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

// describedPlanner is pr's planner with each repo named and described, and
// filing splits in ft when it is not nil.
func (pr *placeRun) describedPlanner(t *testing.T, ft *filetracker.Tracker) *Planner {
	t.Helper()
	arch, err := NewArchitect(pr.rt, pr.st, ArchitectConfig{RunID: pr.runID, Dir: pr.api, AddDirs: []string{pr.web}, Owner: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := PlannerConfig{RunID: pr.runID, Epic: "FLEET", Repo: pr.api, GitHubRepo: "o/api",
		Name: "backend", Description: "The fleet API and its database", Stack: "Go 1.25 and SQLite",
		OtherRepos: []Repo{{GitHubRepo: "o/web", Dir: pr.web, Name: "ui", Description: "The web app operators use", Stack: "Next.js"}},
		Team:       "FLEET", ReadyState: "Todo"}
	if ft != nil {
		cfg.Filer = ft
	}
	pl, err := NewPlanner(arch, pr.st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

func fleetTracker(t *testing.T) *filetracker.Tracker {
	t.Helper()
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "FLEET", Statuses: []string{"Backlog", "Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	return ft
}

// The architect routes a ticket from its criteria and what each repo holds:
// it is told each repo's name, description and stack, and its reason is
// kept as why the ticket is built there.
func TestTheArchitectRoutesByWhatEachRepoHolds(t *testing.T) {
	t.Parallel()
	pr := newPlaceRun(t, `{"choices": {"repo": "o/web", "confidence": "sure"}, "reason": "operators see it, and o/web is the web app operators use"}`)
	p, err := pr.describedPlanner(t, nil).Plan(context.Background(), []Ticket{{Key: "W-1", Title: "Show each fleet's size",
		Description: "## Acceptance criteria\n\n* An operator sees each fleet's size"}})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := p.Ticket("W-1")
	if !ok || e.Repo != "o/web" || !strings.Contains(e.RepoWhy, "web app operators use") {
		t.Fatalf("W-1 = %+v (planned %v), want it in o/web with the architect's reason", e, ok)
	}
	turns := pr.placingTurns()
	if len(turns) != 1 {
		t.Fatalf("placing turns = %d, want 1", len(turns))
	}
	for _, want := range []string{"o/api (backend)", "The fleet API and its database", "Go 1.25 and SQLite",
		"o/web (ui)", "The web app operators use", "Next.js", "An operator sees each fleet's size"} {
		if !strings.Contains(turns[0], want) {
			t.Errorf("placing turn does not say %q:\n%s", want, turns[0])
		}
	}
	if strings.Contains(turns[0], placeSplit) {
		t.Errorf("a plan that cannot file tickets offered a split:\n%s", turns[0])
	}
	if len(p.Repos) != 2 || p.Repos[0].Description != "The fleet API and its database" || p.Repos[1].Name != "ui" || p.Repos[1].Stack != "Next.js" {
		t.Errorf("plan repos = %+v, want both with their names, descriptions and stacks", p.Repos)
	}
}

const splitReply = `{"parts": [
 {"repo": "o/web", "title": "Show each fleet's size", "criteria": ["The fleet page shows each fleet's size"]},
 {"repo": "o/api", "title": "Serve each fleet's size", "criteria": ["GET /fleets returns each fleet's size"]}],
 "contract": {"surface": "fleet-api", "producer": "o/api", "text": "GET /fleets returns [{\"id\": string, \"size\": int}]"},
 "reason": "the page needs a field the API does not serve yet"}`

// splitRun is a placing run whose architect splits FLEET-1 across the two
// repos, filing in a real file tracker.
func splitRun(t *testing.T, reply string) (*placeRun, *filetracker.Tracker, Plan) {
	t.Helper()
	pr := newPlaceRun(t, `{"choices": {"repo": "split", "confidence": "sure"}, "reason": "it changes both the API and the page"}`)
	inner := pr.rt.reply
	pr.rt.reply = func(req runtime.Request) string {
		if strings.Contains(questionOf(req.Prompt), splitQuestionText) {
			return reply
		}
		return inner(req)
	}
	ft := fleetTracker(t)
	orig, err := ft.Create(context.Background(), tracker.NewTicket{Team: "FLEET", Status: "Todo", Title: "Fleet sizes",
		Description: "## Acceptance criteria\n\n* An operator sees each fleet's size on the fleet page"})
	if err != nil {
		t.Fatal(err)
	}
	if orig.Key != "FLEET-1" {
		t.Fatalf("original = %s, want FLEET-1", orig.Key)
	}
	p, err := pr.describedPlanner(t, ft).Plan(context.Background(), []Ticket{{Key: orig.Key, Title: orig.Title, Description: orig.Description}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return pr, ft, p
}

// A ticket needing changes in two repos is split into one ticket per repo,
// filed through the tracker in the ready status, producer first, each with
// its repo, its side of the contract and its own criteria; the original
// gets a comment naming the parts.
func TestASplitIsFiledThroughTheTracker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, ft, _ := splitRun(t, splitReply)
	for key, want := range map[string][]string{
		"FLEET-2": {"Repo: o/api", "Split from FLEET-1", "* GET /fleets returns each fleet's size", "produces the contract fleet-api", "GET /fleets returns [{"},
		"FLEET-3": {"Repo: o/web", "Split from FLEET-1", "* The fleet page shows each fleet's size", "consumes the contract o/api:fleet-api", "FLEET-2 produces", "GET /fleets returns [{"},
	} {
		checkPart(t, ft, key, want)
	}
	comments, err := ft.Comments(ctx, "FLEET-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || !strings.Contains(comments[0].Body, "FLEET-2") || !strings.Contains(comments[0].Body, "o/api:fleet-api") {
		t.Errorf("FLEET-1 comments = %+v, want one naming the parts and the contract", comments)
	}
}

// checkPart checks a filed part is ready, says each of want, and has one
// criterion and nothing of the contract among its criteria.
func checkPart(t *testing.T, ft *filetracker.Tracker, key string, want []string) {
	t.Helper()
	tk, err := ft.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Status != "Todo" {
		t.Errorf("%s status = %q, want the ready status Todo", key, tk.Status)
	}
	for _, w := range want {
		if !strings.Contains(tk.Description, w) {
			t.Errorf("%s description does not say %q:\n%s", key, w, tk.Description)
		}
	}
	if crit := tracker.Criteria(tk.Description); strings.Count(crit, "* ") != 1 || strings.Contains(crit, "contract") {
		t.Errorf("%s criteria = %q, want its one criterion and nothing of the contract", key, crit)
	}
}

// The split's parts are planned in their repos with the contract between
// them: the producer produces it and the consumer waits for it to freeze.
// The original is held, built as its parts.
func TestASplitsPartsArePlannedWithTheirContract(t *testing.T) {
	t.Parallel()
	_, _, p := splitRun(t, splitReply)
	if _, ok := p.Ticket("FLEET-1"); ok {
		t.Fatal("FLEET-1 was planned, want it split")
	}
	why, held := p.Held("FLEET-1")
	if !held || !strings.Contains(why, "FLEET-2 in o/api") || !strings.Contains(why, "FLEET-3 in o/web") {
		t.Errorf("FLEET-1 held = %v (%q), want it held as split into FLEET-2 and FLEET-3", held, why)
	}
	pa, ok := p.Ticket("FLEET-2")
	if !ok || pa.Repo != "o/api" || !strings.Contains(pa.RepoWhy, "split from FLEET-1") || !slices.Equal(pa.Produces, []string{"fleet-api"}) {
		t.Errorf("FLEET-2 = %+v (planned %v), want it in o/api producing fleet-api", pa, ok)
	}
	pw, ok := p.Ticket("FLEET-3")
	if !ok || pw.Repo != "o/web" || !slices.Equal(pw.Consumes, []string{"o/api:fleet-api"}) || pw.Ready() {
		t.Errorf("FLEET-3 = %+v (planned %v), want it in o/web consuming o/api:fleet-api and waiting for it", pw, ok)
	}
}

// A split is kept in the plan, recorded as an event on the original, and
// shown with the plan for a person to approve.
func TestASplitIsRecordedAndShownWithThePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pr, _, p := splitRun(t, splitReply)
	if len(p.Splits) != 1 {
		t.Fatalf("splits = %+v, want one", p.Splits)
	}
	s := p.Splits[0]
	if s.Key != "FLEET-1" || len(s.Parts) != 2 || s.Parts[0].Key != "FLEET-2" || s.Parts[0].Repo != "o/api" || s.Parts[1].Key != "FLEET-3" ||
		s.Contract.Surface != "fleet-api" || s.Contract.Producer != "o/api" || s.Contract.Path != "docs/contracts/fleet-api.md" ||
		!strings.Contains(s.Reason, "does not serve yet") {
		t.Errorf("split = %+v, want FLEET-1 into FLEET-2 (o/api, producer) and FLEET-3 (o/web) with the contract at its default path", s)
	}
	evs, err := pr.st.ListSubjectEvents(ctx, pr.runID, "FLEET-1", EventTicketSplit)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "FLEET-3") || !strings.Contains(evs[0].Body, "fleet-api") {
		t.Errorf("split events = %+v, want one naming the parts and the contract", evs)
	}
	shown := Format(store.Run{ID: pr.runID, Epic: "FLEET"}, p, store.Plan{}, nil)
	for _, want := range []string{"Splits (approved with the plan)", "FLEET-1 split into FLEET-2 (o/api) and FLEET-3 (o/web)", "contract o/api:fleet-api"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the plan shown does not say %q:\n%s", want, shown)
		}
	}
}

// A split the planner cannot use, twice, is put to a person, holding only
// the ticket, and nothing is filed.
func TestAnUnusableSplitHoldsTheTicketForAPerson(t *testing.T) {
	t.Parallel()
	one := `{"parts": [{"repo": "o/web", "title": "All of it", "criteria": ["c"]}], "contract": {"surface": "s", "producer": "o/web", "text": "t"}, "reason": "r"}`
	_, ft, p := splitRun(t, one)
	if _, held := p.Held("FLEET-1"); !held {
		t.Fatalf("FLEET-1 is not held: %+v", p)
	}
	if _, err := ft.Get(context.Background(), "FLEET-2"); err == nil {
		t.Error("FLEET-2 was filed for an unusable split")
	}
	if len(p.Splits) != 0 {
		t.Errorf("splits = %+v, want none", p.Splits)
	}
}

func TestCheckSplit(t *testing.T) {
	t.Parallel()
	repos := []string{"o/api", "o/web"}
	part := func(repo string) splitPartReply {
		return splitPartReply{Repo: repo, Title: "t", Criteria: []string{"c"}}
	}
	ok := splitReplyBody{Parts: []splitPartReply{part("o/api"), part("o/web")},
		Contract: SplitContract{Surface: "s", Producer: "o/api", Text: "t"}, Reason: "r"}
	for _, c := range []struct {
		name string
		edit func(*splitReplyBody)
		want string
	}{
		{"usable", func(*splitReplyBody) {}, ""},
		{"one part", func(r *splitReplyBody) { r.Parts = r.Parts[:1] }, "two"},
		{"repo twice", func(r *splitReplyBody) { r.Parts[1].Repo = "o/api" }, "twice"},
		{"repo not held", func(r *splitReplyBody) { r.Parts[1].Repo = "o/ops" }, "o/ops"},
		{"no title", func(r *splitReplyBody) { r.Parts[0].Title = " " }, "title"},
		{"no criteria", func(r *splitReplyBody) { r.Parts[0].Criteria = nil }, "criteria"},
		{"no surface", func(r *splitReplyBody) { r.Contract.Surface = "" }, "surface"},
		{"surface with a repo", func(r *splitReplyBody) { r.Contract.Surface = "o/api:s" }, "surface"},
		{"producer not a part", func(r *splitReplyBody) { r.Contract.Producer = "o/ops" }, "producer"},
		{"no contract text", func(r *splitReplyBody) { r.Contract.Text = "" }, "text"},
		{"no reason", func(r *splitReplyBody) { r.Reason = "" }, "reason"},
	} {
		r := ok
		r.Parts = slices.Clone(ok.Parts)
		c.edit(&r)
		err := checkSplit(r, repos)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v, want it usable", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want an error saying %q", c.name, err, c.want)
		}
	}
}
