package plan

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The plan holds two tickets apart only for a design dependency.
// Sharing a file or a surface alone does not: both build at once and merge
// in order, the later one brought up to date with the base.

func TestTwoTicketsSharingAFileButNoContractAreNotHeldApart(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "billing.invoices", Paths: []string{"internal/billing/invoices.go"}}}
	p := Derive(surfaces, []Ticket{
		{Key: "BILL-1", Produces: []string{"billing.invoices"}},
		{Key: "BILL-2", Produces: []string{"billing.invoices"}},
	}, nil)
	if len(p.ConflictSets) != 0 {
		t.Fatalf("conflict sets = %+v, want none: they share a file, not a design", p.ConflictSets)
	}
	if p.Conflicts("BILL-1", "BILL-2") {
		t.Error("BILL-1 and BILL-2 conflict, want both to start at once")
	}
	for _, k := range []string{"BILL-1", "BILL-2"} {
		if e, _ := p.Ticket(k); !e.Ready() {
			t.Errorf("%s waits for %v %v, want it ready", k, e.WaitsForTickets, e.WaitsForContracts)
		}
	}
	if len(p.Overlaps) != 1 || p.Overlaps[0].Class != OverlapAdditive {
		t.Errorf("overlaps = %+v, want one additive overlap: they merge in order", p.Overlaps)
	}
	if s := surfaces[0]; s.Exclusive() {
		t.Error("a surface with no design is held alone, want several holders")
	}
}

func TestTwoTicketsWhereOneChangesAContractTheOtherUsesAreHeldApart(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "billing.invoice-api", Paths: []string{"internal/billing/api.go"}, Design: true, Symbols: []string{"type Invoice"}}}
	p := Derive(surfaces, []Ticket{
		{Key: "BILL-1", Produces: []string{"billing.invoice-api"}},
		{Key: "BILL-2", Consumes: []string{"billing.invoice-api"}},
	}, nil)
	user, _ := p.Ticket("BILL-2")
	if !slices.Equal(user.WaitsForContracts, []string{"billing.invoice-api"}) {
		t.Errorf("BILL-2 waits for %v, want the invoice API contract", user.WaitsForContracts)
	}
	if len(p.Overlaps) != 1 || p.Overlaps[0].Class != OverlapDefining || p.Overlaps[0].Definer != "BILL-1" {
		t.Fatalf("overlaps = %+v, want BILL-1 defining what BILL-2 uses", p.Overlaps)
	}
	if !strings.Contains(p.Overlaps[0].Why, "type Invoice") {
		t.Errorf("why = %q, want it to name the exact thing BILL-2 relies on", p.Overlaps[0].Why)
	}
}

func TestTwoTicketsBothChangingADesignAreHeldApartNamingTheThing(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "db.migrations", Paths: []string{"migrations/**"}, Design: true, Symbols: []string{"migration order"}}}
	p := Derive(surfaces, []Ticket{
		{Key: "BILL-1", Produces: []string{"db.migrations"}},
		{Key: "BILL-2", Produces: []string{"db.migrations"}},
	}, nil)
	if !p.Conflicts("BILL-1", "BILL-2") {
		t.Fatal("BILL-1 and BILL-2 both change the migration order, want them held apart")
	}
	cs := p.ConflictSets[0]
	if !slices.Equal(cs.Things, []string{"migration order"}) || !strings.Contains(cs.Why, "migration order") {
		t.Errorf("conflict set = %+v, want it to name the migration order and why", cs)
	}
	if !strings.Contains(strings.Join(p.Waits("BILL-2"), "\n"), "migration order") {
		t.Errorf("waits = %v, want them to name the thing both change", p.Waits("BILL-2"))
	}
}

func TestADesignIsTakenFromAContractOrTheMigrationsOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    Surface
		want bool
	}{
		{Surface{Name: "a", Paths: []string{"a.go"}}, false},
		{Surface{Name: "a", Paths: []string{"a.go"}, Design: true}, true},
		{Surface{Name: "a", Paths: []string{"a.go"}, Contract: "api/a.yaml"}, true},
		{Surface{Name: "a", Paths: []string{"migrations/**"}, Owner: "db"}, true},
		{Surface{Name: "a", Paths: []string{"a.go"}, Design: true, Additive: true}, false},
		{Surface{Name: "a", Paths: []string{"docs/a.md"}, Design: true}, false},
		{Surface{Name: "a", Paths: []string{"api/swagger.json"}, Design: true, SharedAppend: true}, false},
	} {
		if got := tc.s.Exclusive(); got != tc.want {
			t.Errorf("%+v held alone = %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestASharedAppendFileCausesNoHold(t *testing.T) {
	t.Parallel()
	surfaces := MarkSharedAppend([]Surface{
		{Name: "api.swagger", Paths: []string{"api/swagger.json"}, Design: true},
		{Name: "api.handlers", Paths: []string{"internal/api/*.go"}, Design: true},
	}, []string{"api/swagger.json", "docs/**"})
	if !surfaces[0].SharedAppend || surfaces[1].SharedAppend {
		t.Fatalf("surfaces = %+v, want only the swagger file shared-append", surfaces)
	}
	p := Derive(surfaces, []Ticket{
		{Key: "API-1", Produces: []string{"api.swagger"}},
		{Key: "API-2", Produces: []string{"api.swagger"}},
		{Key: "API-3", Consumes: []string{"api.swagger"}},
	}, nil)
	if len(p.ConflictSets) != 0 || p.Conflicts("API-1", "API-2") {
		t.Errorf("conflict sets = %+v, want none on a shared-append file", p.ConflictSets)
	}
	if e, _ := p.Ticket("API-3"); !e.Ready() {
		t.Errorf("API-3 waits for %v, want none on a shared-append file", e.WaitsForContracts)
	}
}

// The planner marks the surfaces the pack names as shared-append before it
// derives the plan, keeps the store's copy open to several holders, and
// records the globs with the plan for the run's record.
func TestThePlannerMarksThePacksSharedAppendFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M"), classify("produces", "S")}}
	pl, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo, SharedAppend: []string{"api/**"}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := pl.Plan(ctx, []Ticket{{Key: "B-1"}, {Key: "B-2"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(p.Surfaces) != 1 || !p.Surfaces[0].SharedAppend || len(p.ConflictSets) != 0 {
		t.Errorf("surfaces %+v, conflict sets %+v; want the API shared-append and no hold", p.Surfaces, p.ConflictSets)
	}
	if !slices.Equal(p.SharedAppend, []string{"api/**"}) {
		t.Errorf("plan's shared-append files = %v, want the pack's", p.SharedAppend)
	}
	sfs, err := st.ListSurfaces(ctx, r.ID)
	if err != nil || len(sfs) != 1 || !sfs[0].Additive {
		t.Errorf("stored surfaces = %+v, %v; want the API open to several holders", sfs, err)
	}
}

func TestSharedAppendMatchesGlobs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		globs []string
		file  string
		want  bool
	}{
		{[]string{"docs/**"}, "docs/a/b.md", true},
		{[]string{"api/*.json"}, "api/swagger.json", true},
		{[]string{"api/*.json"}, "api/v1/swagger.json", false},
		{[]string{"CLAUDE.md"}, "CLAUDE.md", true},
		{[]string{"**/CLAUDE.md"}, "web/CLAUDE.md", true},
		{nil, "CLAUDE.md", false},
	} {
		if got := SharedAppendFile(tc.globs, tc.file); got != tc.want {
			t.Errorf("SharedAppendFile(%v, %s) = %v, want %v", tc.globs, tc.file, got, tc.want)
		}
	}
}

// bare is sets without what each says it holds on and why, for tests that
// compare only which tickets each holds apart on which surface.
func bare(sets []ConflictSet) []ConflictSet {
	out := slices.Clone(sets)
	for i := range out {
		out[i].Things, out[i].Why = nil, ""
	}
	return out
}

func TestSurfaceMapReadsDesignAndSymbols(t *testing.T) {
	t.Parallel()
	in := []Surface{{Name: "billing.api", Paths: []string{"a.go"}, Design: true, Symbols: []string{"func Total", "GET /invoices"}}}
	got, err := ParseSurfaces([]byte(FormatSurfaces(in)))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Design || !slices.Equal(got[0].Symbols, in[0].Symbols) {
		t.Errorf("round trip = %+v, want %+v", got, in)
	}
}
