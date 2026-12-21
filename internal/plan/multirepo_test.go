package plan

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// routeRunner replies to each turn with what reply says for it, so a test
// of several repos need not script the order turns come in.
type routeRunner struct {
	mu    sync.Mutex
	reply func(req runtime.Request) string
	reqs  []runtime.Request
}

func (r *routeRunner) Start(_ context.Context, req runtime.Request) (runtime.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
	return runtime.Result{SessionID: "s", Text: r.reply(req)}, nil
}

const (
	apiClaude = "# API rules\n\nBranches: `{KEY}-{slug}`\n"
	webClaude = "# Web rules\n\nBranches: `web/{key}-{slug}`\n"
)

// twoRepoPlan is a plan of A-1 in o/api, which adds the invoice API, and
// W-1 in o/web, which shows invoices from it, each repo with its own
// CLAUDE.md and no kept surface map.
func twoRepoPlan(t *testing.T) (p Plan, api, web string, rt *routeRunner) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "INV", StartedBy: "naresh", State: store.RunPlanned, Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunRepos(ctx, r.ID, []store.RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	api, web = t.TempDir(), t.TempDir()
	writeText(t, filepath.Join(api, "CLAUDE.md"), apiClaude)
	writeText(t, filepath.Join(web, "CLAUDE.md"), webClaude)
	gitRepo(t, api)
	gitRepo(t, web)
	rt = &routeRunner{reply: func(req runtime.Request) string { return twoRepoReply(req, api, web) }}
	arch, err := NewArchitect(rt, st, ArchitectConfig{RunID: r.ID, Dir: api, AddDirs: []string{web}, Args: []string{"--x"}, Owner: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := NewPlanner(arch, st, PlannerConfig{RunID: r.ID, Epic: "INV", Repo: api, GitHubRepo: "o/api",
		OtherRepos: []Repo{{GitHubRepo: "o/web", Dir: web}}})
	if err != nil {
		t.Fatal(err)
	}
	p, err = pl.Plan(ctx, []Ticket{{Key: "A-1", Title: "Add invoice API", Repo: "o/api"}, {Key: "W-1", Title: "Show invoices", Repo: "o/web"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return p, api, web, rt
}

// twoRepoReply is the architect's reply to each turn of twoRepoPlan.
func twoRepoReply(req runtime.Request, api, web string) string {
	// Earlier decisions are in the prompt too, so only its question counts.
	pr := questionOf(req.Prompt)
	switch {
	case strings.Contains(pr, surfacesQuestion) && req.Dir == api:
		return `{"surfaces": [{"name": "invoice-api", "paths": ["api/**"], "contract": "docs/contracts/invoice.md"}], "reason": "r"}`
	case strings.Contains(pr, surfacesQuestion) && req.Dir == web:
		return `{"surfaces": [{"name": "pages", "paths": ["src/pages/**"]}], "reason": "r"}`
	case strings.Contains(pr, "How does A-1 relate"):
		return `{"choices": {"surface:invoice-api": "produces", "size": "S"}, "builds_on": [], "files": {"surface:invoice-api": ["api/invoice.go"]}, "reason": "r"}`
	case strings.Contains(pr, "How does W-1 relate"):
		return `{"choices": {"surface:pages": "produces", "surface:o/api:invoice-api": "consumes", "size": "S"}, "builds_on": [], "reason": "r"}`
	case strings.Contains(pr, "# API rules"):
		return `{"branch": {"template": "{KEY}-{slug}", "file": "CLAUDE.md", "quote": "Branches: ` + "`{KEY}-{slug}`" + `"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`
	case strings.Contains(pr, "# Web rules"):
		return `{"branch": {"template": "web/{key}-{slug}", "file": "CLAUDE.md", "quote": "Branches: ` + "`web/{key}-{slug}`" + `"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`
	}
	return "no reply scripted"
}

func TestATwoRepoPlanWritesASurfaceMapInEachRepo(t *testing.T) {
	t.Parallel()
	p, api, web, _ := twoRepoPlan(t)
	for _, c := range []struct {
		dir, ticket, surface string
	}{{api, "A-1", "invoice-api"}, {web, "W-1", "pages"}} {
		maps, err := ReadSurfaceMaps(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(maps) != 1 || !slices.Equal(maps[0].Tickets, []string{c.ticket}) || len(maps[0].Surfaces) != 1 || maps[0].Surfaces[0].Name != c.surface {
			t.Errorf("maps in %s = %+v, want one of %s with %s", c.dir, maps, c.ticket, c.surface)
		}
	}
	want := []RepoMap{{Repo: "o/api", From: SurfacesFromArchitect, Path: ".afm/surfaces/inv.toml"}, {Repo: "o/web", From: SurfacesFromArchitect, Path: ".afm/surfaces/inv.toml"}}
	if !slices.Equal(p.SurfaceMaps, want) {
		t.Errorf("SurfaceMaps = %+v, want %+v", p.SurfaceMaps, want)
	}
	for _, s := range p.Surfaces {
		if s.Repo == "" {
			t.Errorf("surface %s has no repo, want its map's", s.Name)
		}
	}
}

func TestATwoRepoPlanAppliesEachRepoNamingToItsOwnTickets(t *testing.T) {
	t.Parallel()
	p, _, _, _ := twoRepoPlan(t)
	if e, _ := p.Ticket("A-1"); e.Branch != "A-1-add-invoice-api" {
		t.Errorf("A-1 branch = %q, want o/api's shape", e.Branch)
	}
	if e, _ := p.Ticket("W-1"); e.Branch != "web/w-1-show-invoices" {
		t.Errorf("W-1 branch = %q, want o/web's shape", e.Branch)
	}
	for repo, want := range map[string]string{"o/api": "{KEY}-{slug}", "o/web": "web/{key}-{slug}", "o/other": "{KEY}-{slug}"} {
		if got := p.ShapesFor(repo).Branch; got != want {
			t.Errorf("ShapesFor(%s).Branch = %q, want %q", repo, got, want)
		}
	}
}

// A web ticket consumes the API repo's contract: it is offered as a
// cross-repo contract, named repo:name, and the web ticket waits on it.
func TestATicketClassifiesAgainstItsOwnRepoAndConsumesAnothersContracts(t *testing.T) {
	t.Parallel()
	p, _, _, rt := twoRepoPlan(t)
	w, _ := p.Ticket("W-1")
	if !slices.Equal(w.Produces, []string{"pages"}) || !slices.Equal(w.Consumes, []string{"o/api:invoice-api"}) {
		t.Errorf("W-1 produces %v and consumes %v, want pages and o/api:invoice-api", w.Produces, w.Consumes)
	}
	if !slices.Equal(w.WaitsForContracts, []string{"o/api:invoice-api"}) {
		t.Errorf("W-1 waits for %v, want o/api:invoice-api", w.WaitsForContracts)
	}
	for _, req := range rt.reqs {
		q := questionOf(req.Prompt)
		switch {
		case strings.Contains(q, "How does A-1 relate") && strings.Contains(q, "pages"):
			t.Errorf("A-1 was offered o/web's pages, which has no contract:\n%s", q)
		case strings.Contains(q, "How does W-1 relate") && strings.Contains(req.Prompt, "- surface:o/api:invoice-api: produces"):
			t.Errorf("W-1 may produce another repo's surface:\n%s", req.Prompt)
		}
	}
}

// questionOf is a turn's question, without the records and hub state
// before it or the reply format after it.
func questionOf(prompt string) string {
	_, q, _ := strings.Cut(prompt, "\n# Question\n")
	q, _, _ = strings.Cut(q, "\n# Reply\n")
	return q
}

func TestTheArchitectReadsEveryRepoOfTheRun(t *testing.T) {
	t.Parallel()
	_, api, web, rt := twoRepoPlan(t)
	if len(rt.reqs) == 0 {
		t.Fatal("no turns")
	}
	for _, req := range rt.reqs {
		other := web
		if req.Dir == web {
			other = api
		}
		if i := slices.Index(req.Args, "--add-dir"); i < 0 || i+1 >= len(req.Args) || req.Args[i+1] != other {
			t.Errorf("turn in %s has args %v, want --add-dir %s", req.Dir, req.Args, other)
		}
	}
}

// A plan of one repo keeps its one naming and map as before.
func TestAOneRepoPlanHasNoRepoMapsOrNaming(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	if _, err := WriteSurfaceMap(repo, SurfaceMap{Tickets: []string{"XY-12"}, Surfaces: sampleSurfaces[:1]}); err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{classify("neither", "S")}}
	p, err := namingPlanner(t, st, r.ID, rt, repo, "", naming.Shapes{Branch: "{KEY}"}).Plan(ctx, oneTicket())
	if err != nil {
		t.Fatal(err)
	}
	if p.SurfaceMaps != nil || p.RepoNaming != nil {
		t.Errorf("SurfaceMaps = %+v, RepoNaming = %+v; want none in a plan of one repo", p.SurfaceMaps, p.RepoNaming)
	}
	if got := p.ShapesFor("o/any").Branch; got != "{KEY}" {
		t.Errorf("ShapesFor = %q, want the plan's one naming", got)
	}
	if slices.Contains(rt.reqs[0].Args, "--add-dir") {
		t.Errorf("a one-repo turn has args %v", rt.reqs[0].Args)
	}
}
