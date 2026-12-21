package plan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

var (
	routes = Surface{Name: "web.routes", Paths: []string{"web/routes/**"}, Additive: true}
	api    = Surface{Name: "api", Paths: []string{"api/**"}, Design: true}
	files  = Surface{Name: "billing", Paths: []string{"billing/**"}}
)

func TestOverlapsAreClassedDefiningOrAdditive(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		surfaces []Surface
		tickets  []Ticket
		want     []Overlap
	}{
		{"both add to an additive surface", []Surface{routes},
			[]Ticket{{Key: "XY-2", Produces: []string{"web.routes"}}, {Key: "XY-1", Produces: []string{"web.routes"}}},
			[]Overlap{{Surface: "web.routes", Tickets: []string{"XY-1", "XY-2"}, Class: OverlapAdditive}}},
		{"one adds, the other uses it as it is", []Surface{routes},
			[]Ticket{{Key: "XY-1", Produces: []string{"web.routes"}}, {Key: "XY-2", Consumes: []string{"web.routes"}}},
			[]Overlap{{Surface: "web.routes", Tickets: []string{"XY-1", "XY-2"}, Class: OverlapAdditive}}},
		{"one defines the contract the other uses", []Surface{api},
			[]Ticket{{Key: "XY-1", Consumes: []string{"api"}}, {Key: "XY-2", Produces: []string{"api"}}},
			[]Overlap{{Surface: "api", Tickets: []string{"XY-1", "XY-2"}, Class: OverlapDefining, Definer: "XY-2"}}},
		{"both change one design: not classed, held as before", []Surface{api},
			[]Ticket{{Key: "XY-1", Produces: []string{"api"}}, {Key: "XY-2", Produces: []string{"api"}}},
			[]Overlap{{Surface: "api", Tickets: []string{"XY-1", "XY-2"}}}},
		{"both change files of a surface that is no design: additive (DEV-376)", []Surface{files},
			[]Ticket{{Key: "XY-1", Produces: []string{"billing"}}, {Key: "XY-2", Produces: []string{"billing"}}},
			[]Overlap{{Surface: "billing", Tickets: []string{"XY-1", "XY-2"}, Class: OverlapAdditive}}},
		{"two that only use it do not overlap", []Surface{api},
			[]Ticket{{Key: "XY-1", Consumes: []string{"api"}}, {Key: "XY-2", Consumes: []string{"api"}}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := Derive(c.surfaces, c.tickets, nil)
			if !p.OverlapsClassed {
				t.Error("a derived plan is not marked as having its overlaps classed")
			}
			got := slices.Clone(p.Overlaps)
			for i := range got {
				if got[i].Why == "" {
					t.Errorf("overlap %+v says no why", got[i])
				}
				got[i].Why = ""
			}
			if !equalOverlaps(got, c.want) {
				t.Errorf("overlaps = %+v, want %+v", got, c.want)
			}
		})
	}
}

func equalOverlaps(a, b []Overlap) bool {
	return slices.EqualFunc(a, b, func(x, y Overlap) bool {
		return x.Surface == y.Surface && slices.Equal(x.Tickets, y.Tickets) && x.Class == y.Class && x.Definer == y.Definer
	})
}

// An additive overlap holds nobody: the ticket using what another only adds
// to builds from the base at once, and merges in either order.
func TestAdditiveOverlapHoldsNoTicket(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{routes}, []Ticket{{Key: "XY-1", Produces: []string{"web.routes"}}, {Key: "XY-2", Consumes: []string{"web.routes"}}}, nil)
	e, _ := p.Ticket("XY-2")
	if !e.Ready() {
		t.Errorf("XY-2 waits for %v, want ready beside XY-1", e.WaitsForContracts)
	}
	if got := p.MergesAfter("XY-2"); len(got) != 0 {
		t.Errorf("XY-2 merges after %v, want after none", got)
	}
	if got := p.ContractOf("XY-2", "XY-1"); got != "" {
		t.Errorf("XY-2 uses XY-1's contract on %q, want none on an additive overlap", got)
	}
	if !p.Additive("XY-2", "XY-1", "web.routes") || !p.Additive("XY-1", "XY-2", "web.routes") {
		t.Error("the plan does not say XY-1 and XY-2 overlap additively on web.routes")
	}
}

// A defining pair still builds in order: the user waits for the definer's
// contract and merges after it.
func TestDefiningOverlapStillHolds(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{api}, []Ticket{{Key: "XY-1", Produces: []string{"api"}}, {Key: "XY-2", Consumes: []string{"api"}}}, nil)
	e, _ := p.Ticket("XY-2")
	if e.Ready() || !slices.Equal(p.MergesAfter("XY-2"), []string{"XY-1"}) {
		t.Errorf("XY-2 ready = %v, merges after %v; want it waiting for XY-1", e.Ready(), p.MergesAfter("XY-2"))
	}
	if p.Additive("XY-2", "XY-1", "api") {
		t.Error("a defining overlap reads as additive")
	}
}

// A plan approved before overlaps were classed has none; classing it reads
// what each ticket defines or only adds to, once.
func TestPlanApprovedBeforeIsClassedOnce(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{routes, api}, []Ticket{
		{Key: "XY-1", Produces: []string{"web.routes", "api"}},
		{Key: "XY-2", Consumes: []string{"web.routes", "api"}},
	}, nil)
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	// What an older afm saved: no overlaps and no mark.
	var old map[string]any
	if err := json.Unmarshal(body, &old); err != nil {
		t.Fatal(err)
	}
	delete(old, "overlaps")
	delete(old, "overlaps_classed")
	body, _ = json.Marshal(old)
	loaded, err := Load(string(body))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OverlapsClassed || loaded.Additive("XY-2", "XY-1", "web.routes") {
		t.Fatal("an old plan reads as classed")
	}
	if !loaded.ClassOverlaps() {
		t.Fatal("ClassOverlaps did nothing on an old plan")
	}
	if !loaded.Additive("XY-2", "XY-1", "web.routes") || loaded.Additive("XY-2", "XY-1", "api") {
		t.Errorf("overlaps = %+v, want web.routes additive and api defining", loaded.Overlaps)
	}
	if loaded.ClassOverlaps() {
		t.Error("ClassOverlaps classed a plan already classed")
	}
}

func TestPlanShowsEachOverlapsClassAndWhy(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{routes, api}, []Ticket{
		{Key: "XY-1", Produces: []string{"web.routes", "api"}},
		{Key: "XY-2", Consumes: []string{"api"}, Produces: []string{"web.routes"}},
	}, nil)
	got := OverlapsText(p)
	for _, want := range []string{"Overlaps", "XY-1 and XY-2 on web.routes: additive", "XY-1 and XY-2 on api: defining", "XY-1 goes first"} {
		if !strings.Contains(got, want) {
			t.Errorf("overlaps text lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(Format(store.Run{ID: 1, Epic: "ORBIT"}, p, store.Plan{}, nil), "XY-1 and XY-2 on api: defining") {
		t.Error("the plan shown does not list the overlaps")
	}
	unclassed := p
	unclassed.Overlaps, unclassed.OverlapsClassed = nil, false
	if got := OverlapsText(unclassed); !strings.Contains(got, "not classed") {
		t.Errorf("an unclassed plan's overlaps read %q, want it saying they are not classed", got)
	}
}
