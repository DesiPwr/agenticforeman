package plan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

const invoiceSurfaces = `{"surfaces": [{"name": "billing.invoice-api", "paths": ["api/**"], "contract": "docs/contracts/invoice.md"}], "reason": "BILL-12 adds the API the others call"}`

// classify is the architect's answer for the invoice surface; one that
// produces it names the file it changes there, so the change is shown.
func classify(rel, size string) string {
	files := ""
	if rel == store.RelProduces {
		files = `, "files": {"surface:billing.invoice-api": ["api/invoice.go"]}`
	}
	return `{"choices": {"surface:billing.invoice-api": "` + rel + `", "size": "` + size + `"}` + files + `, "reason": "from its description"}`
}

func samplePlanTickets() []Ticket {
	tickets := threeTickets()
	for i := range tickets {
		tickets[i].Produces, tickets[i].Consumes, tickets[i].Size = nil, nil, ""
	}
	return tickets // BILL-13, BILL-12, BILL-14
}

func newPlanner(t *testing.T, st *store.Store, runID int64, rt Runner, repo string) *Planner {
	t.Helper()
	gitRepo(t, repo)
	p, err := NewPlanner(newArchitect(t, st, runID, rt), st, PlannerConfig{RunID: runID, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlannerPlansThreeTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("consumes", "M"), classify("produces", "L"), classify("consumes", "S")}}

	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, samplePlanTickets())
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if e, _ := p.Ticket("BILL-12"); e.Role != RoleFoundation || !e.Ready() || e.Size != SizeL {
		t.Errorf("BILL-12 = %+v, want a ready foundation ticket", e)
	}
	for _, k := range []string{"BILL-13", "BILL-14"} {
		if e, _ := p.Ticket(k); e.Role != RoleConsumer || e.Ready() {
			t.Errorf("%s = %+v, want a waiting consumer", k, e)
		}
	}
	if !slices.Equal(p.Order, []string{"BILL-12", "BILL-14", "BILL-13"}) {
		t.Errorf("order = %v", p.Order)
	}
	checkGraphRecorded(t, st, r.ID, repo)
	checkClassifications(t, st, r.ID, rt)
	checkPlanSaved(t, st, r.ID, p)
}

func checkGraphRecorded(t *testing.T, st *store.Store, runID int64, repo string) {
	t.Helper()
	ctx := context.Background()
	// The surface map is kept in the repo, with the tickets it is for.
	maps, err := ReadSurfaceMaps(repo)
	if err != nil || len(maps) != 1 || len(maps[0].Surfaces) != 1 || maps[0].Surfaces[0].Name != "billing.invoice-api" ||
		!slices.Equal(maps[0].Tickets, []string{"BILL-13", "BILL-12", "BILL-14"}) {
		t.Errorf("surface maps = %+v, %v", maps, err)
	}
	// The store has the surfaces and the plan graph's edges, so the
	// scheduler holds the consumers until the contract is frozen.
	if ss, _ := st.ListSurfaces(ctx, runID); len(ss) != 1 || !slices.Equal(ss[0].Paths, []string{"api/**"}) {
		t.Errorf("stored surfaces = %+v", ss)
	}
	consumers, _ := st.ConsumersOf(ctx, runID, "billing.invoice-api")
	if !slices.Equal(consumers, []string{"BILL-13", "BILL-14"}) {
		t.Errorf("consumers = %v", consumers)
	}
	for key, want := range map[string][]string{"BILL-12": nil, "BILL-13": {"billing.invoice-api"}} {
		got, err := st.UnfrozenConsumed(ctx, runID, key)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("UnfrozenConsumed(%s) = %v, %v; want %v", key, got, err, want)
		}
	}
}

// checkClassifications: every turn was a decision with its reason and ticket.
func checkClassifications(t *testing.T, st *store.Store, runID int64, rt *fakeRunner) {
	t.Helper()
	ds, _ := st.ListDecisions(context.Background(), runID)
	if len(ds) != 4 {
		t.Fatalf("%d decisions, want 4 (surfaces and three tickets)", len(ds))
	}
	if ds[2].Answer != "surface:billing.invoice-api=produces, size=L" || !slices.Equal(ds[2].Tickets, []string{"BILL-12"}) || ds[2].Reason == "" {
		t.Errorf("BILL-12's decision = %+v", ds[2])
	}
	if !strings.Contains(rt.reqs[1].Prompt, "surface:billing.invoice-api: produces | consumes | neither") ||
		!strings.Contains(rt.reqs[1].Prompt, "Show invoice totals") {
		t.Errorf("classification prompt:\n%s", rt.reqs[1].Prompt)
	}
}

// checkPlanSaved: the plan is saved whole, waiting for approval.
func checkPlanSaved(t *testing.T, st *store.Store, runID int64, p Plan) {
	t.Helper()
	sp, err := st.GetPlan(context.Background(), runID)
	if err != nil || sp.Approved() {
		t.Fatalf("saved plan %+v, %v", sp, err)
	}
	loaded, err := Load(sp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, p) {
		t.Errorf("loaded plan =\n%+v\nwant\n%+v", loaded, p)
	}
}

func TestPlannerUsesTheRepoSurfaceMap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	path := keepMap(t, repo, "", []string{"A-1", "A-2", "A-3"}, sampleSurfaces)
	rel := func(api, mig, size string) string {
		return `{"choices": {"surface:billing.invoice-api": "` + api + `", "surface:db.migrations": "` + mig + `", "size": "` + size + `"}, "reason": "r"}`
	}
	rt := &fakeRunner{replies: []string{rel("produces", "produces", "M"), rel("neither", "produces", "S")}}
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, []Ticket{{Key: "A-1"}, {Key: "A-2"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(rt.reqs) != 2 {
		t.Errorf("%d turns, want 2: the existing map is not proposed again", len(rt.reqs))
	}
	if p.SurfacesFrom != SurfacesFromFile || p.SurfaceMap != path {
		t.Errorf("surfaces from %q in %q, want %q in %q", p.SurfacesFrom, p.SurfaceMap, SurfacesFromFile, path)
	}
	if len(p.ConflictSets) != 0 {
		t.Errorf("conflict sets = %+v, want none: both produce only the additive db.migrations", p.ConflictSets)
	}
	if ss, _ := st.ListSurfaces(ctx, r.ID); len(ss) != 2 || ss[1].Owner != "db" || !ss[1].Additive {
		t.Errorf("stored surfaces = %+v", ss)
	}
}

// A one-ticket plan writes an empty surface map; a later plan of several
// tickets asks again rather than inheriting "no shared surfaces".
func TestPlannerAsksAgainWhenTheSurfaceMapIsEmpty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	none := `{"surfaces": [], "reason": "one ticket shares nothing"}`
	size := `{"choices": {"size": "S"}, "reason": "r"}`
	first := &fakeRunner{replies: []string{none, size}}
	p, err := newPlanner(t, st, r.ID, first, repo).Plan(ctx, []Ticket{{Key: "A-1"}})
	if err != nil {
		t.Fatalf("first Plan: %v", err)
	}
	if maps, err := ReadSurfaceMaps(repo); err != nil || len(maps) != 1 || len(maps[0].Surfaces) != 0 || p.SurfacesFrom != SurfacesFromArchitect {
		t.Fatalf("first plan kept %+v, %v, from %q; want an empty map from the architect", maps, err, p.SurfacesFrom)
	}

	st2, r2 := openStore(t)
	second := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M"), classify("produces", "S")}}
	p, err = newPlanner(t, st2, r2.ID, second, repo).Plan(ctx, []Ticket{{Key: "B-1"}, {Key: "B-2"}})
	if err != nil {
		t.Fatalf("second Plan: %v", err)
	}
	if len(p.Surfaces) != 1 || p.SurfacesFrom != SurfacesFromArchitect {
		t.Errorf("surfaces = %+v from %q, want the architect's one surface", p.Surfaces, p.SurfacesFrom)
	}
	if !reflect.DeepEqual(bare(p.ConflictSets), []ConflictSet{{Surface: "billing.invoice-api", Tickets: []string{"B-1", "B-2"}}}) {
		t.Errorf("conflict sets = %+v", p.ConflictSets)
	}
	if maps, _ := ReadSurfaceMaps(repo); len(maps) != 2 {
		t.Errorf("surface maps = %+v, want the new map kept beside the first", maps)
	}
}

// An empty map is still enough for the ticket it was proposed for: one
// ticket shares nothing, so there is nothing to ask.
func TestPlannerKeepsAnEmptySurfaceMapForItsTicket(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	repo := t.TempDir()
	keepMap(t, repo, "", []string{"A-1"}, nil)
	rt := &fakeRunner{replies: []string{`{"choices": {"size": "S"}, "reason": "r"}`}}
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(context.Background(), []Ticket{{Key: "A-1"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(rt.reqs) != 1 || p.SurfacesFrom != SurfacesFromFile {
		t.Errorf("%d turns, from %q; want one turn and the map from the file", len(rt.reqs), p.SurfacesFrom)
	}
}

// keepMap keeps a surface map in repo for epic's tickets and returns its
// path.
func keepMap(t *testing.T, repo, epic string, tickets []string, surfaces []Surface) string {
	t.Helper()
	path, err := WriteSurfaceMap(repo, SurfaceMap{Epic: epic, Tickets: tickets, Surfaces: surfaces})
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func epicPlanner(t *testing.T, rt Runner, repo, epic string) *Planner {
	t.Helper()
	st, r := openStore(t)
	gitRepo(t, repo)
	p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Epic: epic, Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A map kept for one epic says nothing about another's tickets: ORBIT's plan
// once reused XY-3305's convoy-only map, got no conflict sets, and could
// have built colliding tickets side by side. Each epic gets its own map,
// and the first epic's stays as it was.
func TestAMapKeptForOneEpicIsNotUsedForAnother(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	convoy := []Surface{{Name: "convoy.flows", Paths: []string{"src/convoy/**"}}}
	kept := keepMap(t, repo, "XY-3305", []string{"XY-1", "XY-2"}, convoy)
	before, err := os.ReadFile(filepath.Join(repo, kept))
	if err != nil {
		t.Fatal(err)
	}
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M"), classify("produces", "S")}}
	p, err := epicPlanner(t, rt, repo, "ORBIT").Plan(context.Background(), []Ticket{{Key: "ORBIT-1"}, {Key: "ORBIT-2"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if p.SurfacesFrom != SurfacesFromArchitect || p.SurfaceMap != ".afm/surfaces/orbit.toml" {
		t.Errorf("surfaces from %q in %q, want proposed for this plan and kept in .afm/surfaces/orbit.toml", p.SurfacesFrom, p.SurfaceMap)
	}
	if !reflect.DeepEqual(bare(p.ConflictSets), []ConflictSet{{Surface: "billing.invoice-api", Tickets: []string{"ORBIT-1", "ORBIT-2"}}}) {
		t.Errorf("conflict sets = %+v, want ORBIT's own surface to keep its tickets apart", p.ConflictSets)
	}
	if after, _ := os.ReadFile(filepath.Join(repo, kept)); string(after) != string(before) {
		t.Errorf("XY-3305's map changed:\n%s", after)
	}
	maps, err := ReadSurfaceMaps(repo)
	if err != nil || len(maps) != 2 || maps[0].Epic != "ORBIT" || !slices.Equal(maps[0].Tickets, []string{"ORBIT-1", "ORBIT-2"}) {
		t.Errorf("maps = %+v, %v; want ORBIT's kept beside XY-3305's", maps, err)
	}
}

// Within one epic, a map is reused only when it covers every ticket being
// planned; a new ticket has the architect look again.
func TestAKeptMapIsReusedOnlyForTheTicketsItCovers(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		epic    string
		tickets []string
		want    string
	}{
		"the same tickets":        {"ORBIT", []string{"ORBIT-1", "ORBIT-2"}, SurfacesFromFile},
		"some of its tickets":     {"ORBIT", []string{"ORBIT-2"}, SurfacesFromFile},
		"a ticket not in it":      {"ORBIT", []string{"ORBIT-1", "ORBIT-3"}, SurfacesFromArchitect},
		"its tickets, other epic": {"OTHER", []string{"ORBIT-1", "ORBIT-2"}, SurfacesFromArchitect},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			keepMap(t, repo, "ORBIT", []string{"ORBIT-1", "ORBIT-2"}, sampleSurfaces[:1])
			tickets, replies := consumerTurns(c.tickets, c.want == SurfacesFromArchitect)
			p, err := epicPlanner(t, &fakeRunner{replies: replies}, repo, c.epic).Plan(context.Background(), tickets)
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if p.SurfacesFrom != c.want {
				t.Errorf("surfaces from %q, want %q", p.SurfacesFrom, c.want)
			}
		})
	}
}

// consumerTurns are tickets for keys and the architect's replies planning
// them: a proposed map first when propose is set, then each one consuming.
func consumerTurns(keys []string, propose bool) ([]Ticket, []string) {
	var replies []string
	if propose {
		replies = append(replies, invoiceSurfaces)
	}
	tickets := make([]Ticket, len(keys))
	for i, k := range keys {
		tickets[i] = Ticket{Key: k}
		replies = append(replies, classify("consumes", "S"))
	}
	return tickets, replies
}

// A surface may share a name with the size choice; the two are kept apart
// rather than the ticket being held for a person.
func TestPlannerClassifiesASurfaceNamedSize(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	keepMap(t, repo, "", []string{"A-1"}, []Surface{{Name: "size", Paths: []string{"size/**"}}})
	reply := `{"choices": {"surface:size": "produces", "size": "L"}, "reason": "r"}`
	rt := &fakeRunner{replies: []string{reply}}
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, []Ticket{{Key: "A-1"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if _, held := p.Held("A-1"); held {
		t.Fatal("A-1 was held for a person")
	}
	e, _ := p.Ticket("A-1")
	if e.Size != SizeL || !slices.Equal(e.Produces, []string{"size"}) {
		t.Errorf("A-1 = %+v, want size L producing surface size", e)
	}
}

func TestPlannerHoldsATicketTheArchitectCannotClassify(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	keepMap(t, repo, "", []string{"A-1", "A-2"}, sampleSurfaces[:1])
	bad := `{"choices": {"surface:billing.invoice-api": "owns", "size": "M"}, "reason": "r"}`
	rt := &fakeRunner{replies: []string{bad, bad, classify("consumes", "S")}}
	p, err := newPlanner(t, st, r.ID, rt, repo).Plan(ctx, []Ticket{{Key: "A-1"}, {Key: "A-2"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if why, held := p.Held("A-1"); !held || !strings.Contains(why, "a person") {
		t.Errorf("A-1 held %v (%q), want held for a person", held, why)
	}
	if _, ok := p.Ticket("A-1"); ok || !slices.Equal(p.Order, []string{"A-2"}) {
		t.Errorf("held ticket is still planned: order %v", p.Order)
	}
	evs, _ := st.ListEvents(ctx, r.ID, 0)
	evs = slices.DeleteFunc(evs, func(e store.Event) bool { return e.Subject == ProgressSubject })
	if len(evs) != 1 {
		t.Errorf("%d events besides the plan's progress, want one question", len(evs))
	}
	if pr, _ := ReadProgress(ctx, st, r.ID); pr.Planned != 2 || pr.Tickets[0].Key != "A-1" || pr.Tickets[0].Held == "" {
		t.Errorf("progress = %+v; want both placed, A-1 held", pr)
	}
}

func TestPlannerStopsOnARuntimeFailure(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	boom := errors.New("usage cap")
	_, err := newPlanner(t, st, r.ID, &fakeRunner{err: boom}, t.TempDir()).Plan(context.Background(), samplePlanTickets())
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the runtime's error", err)
	}
}

func TestPlannerAsksAPersonForTheSurfaceMap(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	repo := t.TempDir()
	_, err := newPlanner(t, st, r.ID, &fakeRunner{replies: []string{"no", "no"}}, repo).Plan(context.Background(), samplePlanTickets())
	if !errors.Is(err, ErrNeedsPerson) {
		t.Errorf("err = %v, want ErrNeedsPerson", err)
	}
	if _, err := os.Stat(filepath.Join(repo, SurfaceMapDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a surface map was written without one: %v", err)
	}
}

func TestPlannerRefusesABadSurfaceMap(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeText(t, filepath.Join(repo, SurfaceMapDir, "p.toml"), "nonsense")
	st, r := openStore(t)
	if _, err := newPlanner(t, st, r.ID, &fakeRunner{}, repo).Plan(context.Background(), samplePlanTickets()); err == nil {
		t.Error("Plan with a broken surface map = nil error")
	}
}

func TestNewPlannerNeedsARunAndRepo(t *testing.T) {
	t.Parallel()
	if _, err := NewPlanner(nil, nil, PlannerConfig{RunID: 1}); err == nil {
		t.Error("no repo: nil error")
	}
	if _, err := NewPlanner(nil, nil, PlannerConfig{Repo: "."}); err == nil {
		t.Error("no run: nil error")
	}
}

func TestLoadRefusesNonsense(t *testing.T) {
	t.Parallel()
	if _, err := Load("not json"); err == nil {
		t.Error("Load(not json) = nil error")
	}
}
