package plan

import (
	"reflect"
	"slices"
	"testing"
)

// threeTickets is the ticket's sample: one producer of the invoice API and two
// consumers of it.
func threeTickets() []Ticket {
	return []Ticket{
		{Key: "BILL-13", Title: "Show invoice totals", Consumes: []string{"billing.invoice-api"}, Size: "M"},
		{Key: "BILL-12", Title: "Invoice API", Produces: []string{"billing.invoice-api"}, Size: "L"},
		{Key: "BILL-14", Title: "Email invoices", Consumes: []string{"billing.invoice-api"}, Size: "S"},
	}
}

func TestDeriveMarksProducerFoundationAndConsumersWaiting(t *testing.T) {
	t.Parallel()
	p := Derive(sampleSurfaces, threeTickets(), nil)

	want := map[string]struct {
		role  string
		ready bool
	}{
		"BILL-12": {RoleFoundation, true},
		"BILL-13": {RoleConsumer, false},
		"BILL-14": {RoleConsumer, false},
	}
	for _, e := range p.Tickets {
		w := want[e.Key]
		if e.Role != w.role || e.Ready() != w.ready {
			t.Errorf("%s: role %s ready %v, want %s ready %v", e.Key, e.Role, e.Ready(), w.role, w.ready)
		}
	}
	consumer, _ := p.Ticket("BILL-13")
	if !slices.Equal(consumer.WaitsForContracts, []string{"billing.invoice-api"}) {
		t.Errorf("BILL-13 waits for %v, want the invoice API contract", consumer.WaitsForContracts)
	}
	if !slices.Equal(p.Order, []string{"BILL-12", "BILL-14", "BILL-13"}) {
		t.Errorf("order = %v, want the foundation first, then the smaller consumer", p.Order)
	}
	if len(p.ConflictSets) != 0 {
		t.Errorf("conflict sets = %v, want none: consumers may build together", p.ConflictSets)
	}
}

func TestDeriveFrozenContractMakesConsumerReady(t *testing.T) {
	t.Parallel()
	p := Derive(sampleSurfaces, threeTickets(), map[string]bool{"billing.invoice-api": true})
	e, _ := p.Ticket("BILL-13")
	if !e.Ready() || e.Role != RoleConsumer {
		t.Errorf("BILL-13 = %+v, want a ready consumer", e)
	}
}

// DEV-73 and DEV-84 consume store.api and tracker.interface,
// and no ticket in the plan produces either, so nobody would ever write a
// contract for them to wait on.
func TestDeriveConsumerOfASurfaceNoTicketProducesBuildsAgainstTheBase(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Name: "store.api", Paths: []string{"internal/store/**"}},
		{Name: "tracker.interface", Paths: []string{"internal/tracker/**"}},
		{Name: "plan.graph", Paths: []string{"internal/plan/**"}},
		{Name: "pack.layout", Paths: []string{"internal/pack/**"}, Design: true},
	}
	p := Derive(surfaces, []Ticket{
		{Key: "DEV-73", Consumes: []string{"store.api", "tracker.interface"}},
		{Key: "DEV-80", Produces: []string{"plan.graph"}},
		{Key: "DEV-84", Produces: []string{"pack.layout"}, Consumes: []string{"store.api", "tracker.interface", "plan.graph"}},
		{Key: "DEV-81", Produces: []string{"pack.layout"}},
	}, nil)

	want := map[string]struct {
		ready  bool
		waits  []string
		onBase []string
	}{
		"DEV-73": {true, nil, []string{"store.api", "tracker.interface"}},
		"DEV-80": {true, nil, nil},
		"DEV-81": {true, nil, nil},
		"DEV-84": {false, []string{"plan.graph"}, []string{"store.api", "tracker.interface"}},
	}
	for _, e := range p.Tickets {
		w := want[e.Key]
		if e.Ready() != w.ready || !slices.Equal(e.WaitsForContracts, w.waits) || !slices.Equal(e.BuildsOnBase, w.onBase) {
			t.Errorf("%s: ready %v, waits for %v, builds on base %v; want ready %v, waits for %v, builds on base %v",
				e.Key, e.Ready(), e.WaitsForContracts, e.BuildsOnBase, w.ready, w.waits, w.onBase)
		}
	}
	wantSets := []ConflictSet{{Surface: "pack.layout", Tickets: []string{"DEV-81", "DEV-84"}}}
	if !reflect.DeepEqual(bare(p.ConflictSets), wantSets) {
		t.Errorf("conflict sets = %+v, want %+v", p.ConflictSets, wantSets)
	}
}

// A ticket that both produces and consumes a surface writes it itself, so it
// does not wait on its own contract, as the store's readiness check agrees.
func TestDeriveOwnProducerDoesNotCountAsAProducer(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "s", Paths: []string{"s/**"}}}, []Ticket{
		{Key: "A-1", Produces: []string{"s"}, Consumes: []string{"s"}},
	}, nil)
	e, _ := p.Ticket("A-1")
	if !e.Ready() || !slices.Equal(e.BuildsOnBase, []string{"s"}) {
		t.Errorf("A-1 = %+v, want ready and building against s as it is", e)
	}
}

func TestDeriveTwoProducersOfADesignSurfaceAreAConflictSet(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "s", Paths: []string{"s/**"}, Design: true}}
	p := Derive(surfaces, []Ticket{
		{Key: "A-3", Produces: []string{"s"}},
		{Key: "A-1", Produces: []string{"s"}},
		{Key: "A-2", Consumes: []string{"s"}},
	}, nil)
	want := []ConflictSet{{Surface: "s", Tickets: []string{"A-1", "A-3"}}}
	if !reflect.DeepEqual(bare(p.ConflictSets), want) {
		t.Errorf("conflict sets = %+v, want %+v", p.ConflictSets, want)
	}
	if !p.Conflicts("A-1", "A-3") || !p.Conflicts("A-3", "A-1") {
		t.Error("A-1 and A-3 do not conflict")
	}
	if p.Conflicts("A-1", "A-2") || p.Conflicts("A-1", "A-1") {
		t.Error("a producer conflicts with a consumer or itself")
	}
	if s, ok := p.Shared("A-3", "A-1"); !ok || s != "s" {
		t.Errorf("Shared(A-3, A-1) = %q, %v; want the surface s", s, ok)
	}
}

// Producers of an additive surface each add their own files or entries, so
// they may build at once: a clash in a shared file is caught by the base
// merge and checks before shipping, as for any change.
func TestDeriveProducersOfAnAdditiveSurfaceAreNotAConflictSet(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "s", Paths: []string{"s/**"}, Additive: true, Design: true}, {Name: "d", Paths: []string{"d/**"}, Design: true}}
	p := Derive(surfaces, []Ticket{
		{Key: "A-1", Produces: []string{"s"}},
		{Key: "A-2", Produces: []string{"s", "d"}},
		{Key: "A-3", Produces: []string{"d"}},
	}, nil)
	want := []ConflictSet{{Surface: "d", Tickets: []string{"A-2", "A-3"}}}
	if !reflect.DeepEqual(bare(p.ConflictSets), want) {
		t.Errorf("conflict sets = %+v, want %+v: only the non-additive surface", p.ConflictSets, want)
	}
	if p.Conflicts("A-1", "A-2") {
		t.Error("A-1 and A-2 conflict, though they share only an additive surface")
	}
}

// One additive tests surface that eight
// backend tickets each add their own test files to queued them one at a time.
func TestDeriveORBITShapeStartsEveryReadyTicketAtOnce(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Name: "tests.integration-orbit", Paths: []string{"tests/integration/orbit/**", "tests/integration/seeders/**"}, Additive: true},
	}
	var tickets []Ticket
	for _, k := range []string{"XY-4058", "XY-4059", "XY-4060", "XY-4061", "XY-4062", "XY-4063", "XY-4064", "XY-4065"} {
		tickets = append(tickets, Ticket{Key: k, Produces: []string{"tests.integration-orbit"}})
	}
	tickets = append(tickets, Ticket{Key: "XY-4066", DependsOn: []string{"XY-4058"}})
	p := Derive(surfaces, tickets, nil)
	if len(p.ConflictSets) != 0 {
		t.Errorf("conflict sets = %+v, want none", p.ConflictSets)
	}
	for _, e := range p.Tickets {
		if e.Key == "XY-4066" {
			continue
		}
		if !e.Ready() {
			t.Errorf("%s waits: %+v", e.Key, e)
		}
		for _, o := range p.Tickets {
			if p.Conflicts(e.Key, o.Key) {
				t.Errorf("%s conflicts with %s", e.Key, o.Key)
			}
		}
	}
}

// In a plan of several repos an additive surface is keyed repo:name, and is
// still left out of the conflict sets.
func TestDeriveAdditiveSurfaceOfOneOfSeveralReposIsNotAConflictSet(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Repo: "o/api", Name: "tests", Paths: []string{"tests/**"}, Additive: true},
		{Repo: "o/web", Name: "tests", Paths: []string{"tests/**"}, Design: true},
	}
	p := Derive(surfaces, []Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"tests"}},
		{Key: "A-2", Repo: "o/api", Produces: []string{"tests"}},
		{Key: "A-3", Repo: "o/web", Produces: []string{"tests"}},
		{Key: "A-4", Repo: "o/web", Produces: []string{"tests"}},
	}, nil)
	want := []ConflictSet{{Repo: "o/web", Surface: "tests", Tickets: []string{"A-3", "A-4"}}}
	if !reflect.DeepEqual(bare(p.ConflictSets), want) {
		t.Errorf("conflict sets = %+v, want %+v", p.ConflictSets, want)
	}
}

func TestDeriveOrder(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "x", Paths: []string{"x"}}, {Name: "y", Paths: []string{"y"}}}, []Ticket{
		{Key: "N-10", Size: "S"},
		{Key: "N-9", Size: "L"},
		{Key: "N-2", Produces: []string{"x"}},
		{Key: "N-3", Produces: []string{"y"}},
		{Key: "N-4", Consumes: []string{"y"}},
		{Key: "N-5", Consumes: []string{"y"}},
		{Key: "N-6", DependsOn: []string{"N-9"}},
	}, nil)
	// Foundation first, the one unblocking more ahead; then tickets that
	// unblock others; then smaller; then by ticket number.
	want := []string{"N-3", "N-2", "N-9", "N-10", "N-4", "N-5", "N-6"}
	if !slices.Equal(p.Order, want) {
		t.Errorf("order = %v, want %v", p.Order, want)
	}
	if p.Rank("N-3") != 0 || p.Rank("N-6") != 6 || p.Rank("ZZ-1") != len(want) {
		t.Errorf("ranks %d %d %d", p.Rank("N-3"), p.Rank("N-6"), p.Rank("ZZ-1"))
	}
	e, _ := p.Ticket("N-6")
	if e.Ready() || !slices.Equal(e.WaitsForTickets, []string{"N-9"}) {
		t.Errorf("N-6 = %+v, want waiting for N-9", e)
	}
	if _, ok := p.Ticket("ZZ-1"); ok {
		t.Error("Ticket found a ticket not in the plan")
	}
}

func TestHeldTickets(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{{Key: "A-1"}}, nil)
	p.Hold("A-2", "the architect could not classify it")
	if why, ok := p.Held("A-2"); !ok || why == "" {
		t.Errorf("Held(A-2) = %q, %v", why, ok)
	}
	if _, ok := p.Held("A-1"); ok {
		t.Error("A-1 held")
	}
	if !p.Planned("A-1") || p.Planned("A-2") || p.Planned("A-3") {
		t.Error("Planned: want only A-1")
	}
}
