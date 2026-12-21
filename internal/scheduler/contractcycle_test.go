package scheduler

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// contractPlanned is a scheduler with builders free and a plan of tickets,
// each surface they produce or consume saved in the store with its links,
// as an approved plan saves them.
func (r *rig) contractPlanned(t *testing.T, builders int, tickets []plan.Ticket) (*Scheduler, plan.Plan) {
	t.Helper()
	links := map[string]map[string]string{}
	for _, tk := range tickets {
		for rel, names := range map[string][]string{store.RelProduces: tk.Produces, store.RelConsumes: tk.Consumes} {
			for _, n := range names {
				if links[n] == nil {
					links[n] = map[string]string{}
				}
				links[n][tk.Key] = rel
			}
		}
	}
	for _, n := range slices.Sorted(maps.Keys(links)) {
		r.linkSurface(t, n, []string{"internal/" + n + "/**"}, links[n])
	}
	p := plan.Derive(nil, tickets, nil)
	return r.planned(t, builders, p), p
}

// freeze proposes and freezes surface's contract, as the architect does
// once the producer's builder proposes it.
func (r *rig) freeze(t *testing.T, surface, producer string) {
	t.Helper()
	ctx := context.Background()
	cv, err := r.store.ProposeContract(ctx, r.runID, surface, "builder-"+producer, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.FreezeContract(ctx, r.runID, surface, cv.Version); err != nil {
		t.Fatal(err)
	}
}

// wantTold checks the inbox and the event log say each of wants.
func wantTold(t *testing.T, r *rig, wants ...string) {
	t.Helper()
	told := r.told(t)
	var refused strings.Builder
	for _, ev := range mustEvents(t, r, EventWaitRefused) {
		refused.WriteString(ev.Body + "\n")
	}
	for _, want := range wants {
		if !strings.Contains(told, want) || !strings.Contains(refused.String(), want) {
			t.Errorf("inbox says %q and event log %q, want %q", told, refused.String(), want)
		}
	}
}

// Shape 1: XY-4767 and XY-4768 each consume a contract the
// other writes, so each waits for a frozen contract the other would only
// freeze by building. The wait graph sees the cycle and ends the wait of
// the one earlier in build order: it starts and writes its own contract,
// and the other starts once that contract is frozen.
func TestTwoTicketsWritingContractsForEachOtherBothStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "XY-4767", "XY-4768")
	s, p := r.contractPlanned(t, 2, []plan.Ticket{
		{Key: "XY-4767", Size: plan.SizeS, Produces: []string{"platform.org"}, Consumes: []string{"platform.user"}},
		{Key: "XY-4768", Size: plan.SizeM, Produces: []string{"platform.user"}, Consumes: []string{"platform.org"}},
	})
	first, second, firstWrites := p.Order[0], p.Order[1], map[string]string{"XY-4767": "platform.org", "XY-4768": "platform.user"}
	logs := logged(s)
	r.builder.hold = true
	done := runAsync(ctx, s)

	if got := started(t, r); got != first {
		t.Fatalf("first build = %s, want %s, earlier in build order", got, first)
	}
	r.freeze(t, firstWrites[first], first)
	if got := started(t, r); got != second {
		t.Fatalf("second build = %s, want %s once %s's contract froze", got, second, first)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ended := first + " goes on without waiting for the " + firstWrites[second] + " contract " + second + " writes"
	wantTold(t, r, "circular wait", ended)
	if !strings.Contains(logs.String(), ended) {
		t.Errorf("log says %q, want %q", logs.String(), ended)
	}
}

// Shape 2: XY-4767 consumes a contract XY-4770 writes while
// the tracker says XY-4767 blocks XY-4770. The tracker blocker afm cannot
// end, so the contract wait is ended: XY-4767 starts, and XY-4770 starts
// once its blocker is done.
func TestAContractWaitOnATicketItBlocksIsEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "XY-4767")
	r.tracker.block(readyTicket("XY-4770"), "XY-4767")
	s, _ := r.contractPlanned(t, 2, []plan.Ticket{
		{Key: "XY-4767", Consumes: []string{"platform.user-classification"}},
		{Key: "XY-4770", Produces: []string{"platform.user-classification"}},
	})
	r.builder.hold = true
	done := runAsync(ctx, s)

	if got := started(t, r); got != "XY-4767" {
		t.Fatalf("first build = %s, want XY-4767", got)
	}
	r.tracker.unblock("XY-4770")
	if got := started(t, r); got != "XY-4770" {
		t.Fatalf("second build = %s, want XY-4770 once its blocker is done", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantTold(t, r, "XY-4770 waits for its blocker XY-4767",
		"XY-4767 goes on without waiting for the platform.user-classification contract XY-4770 writes")
}

// A loop of three contract waits: one goes on, and each of the others
// starts as the contract it waits for is frozen.
func TestALoopOfThreeContractWaitsAllStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s, p := r.contractPlanned(t, 3, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"a"}, Consumes: []string{"c"}},
		{Key: "DEV-2", Produces: []string{"b"}, Consumes: []string{"a"}},
		{Key: "DEV-3", Produces: []string{"c"}, Consumes: []string{"b"}},
	})
	writes := map[string]string{"DEV-1": "a", "DEV-2": "b", "DEV-3": "c"}
	waitsOn := map[string]string{"DEV-1": "DEV-3", "DEV-2": "DEV-1", "DEV-3": "DEV-2"}
	r.builder.hold = true
	done := runAsync(ctx, s)

	first := started(t, r)
	if first != p.Order[0] {
		t.Fatalf("first build = %s, want %s, earliest in build order", first, p.Order[0])
	}
	var got []string
	for k := first; len(got) < 3; {
		got = append(got, k)
		if len(got) == 3 {
			break
		}
		r.freeze(t, writes[k], k)
		next := started(t, r)
		if waitsOn[next] != k {
			t.Fatalf("%s started after %s's contract froze, want the ticket waiting for it", next, k)
		}
		k = next
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 3 {
		t.Errorf("started %v, want all three", got)
	}
	wantTold(t, r, "circular wait", first+" goes on without waiting for the "+writes[waitsOn[first]]+" contract "+waitsOn[first]+" writes")
}

// A loop whose only waits are tracker blockers afm cannot end: it holds
// them for a person with one inbox message naming the tickets and their
// waits, and a consumer of a contract one of them writes shows why it
// waits.
func TestALoopOfBlockersAloneIsPutToAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-3")
	r.tracker.block(readyTicket("DEV-1"), "DEV-2")
	r.tracker.block(readyTicket("DEV-2"), "DEV-1")
	s, _ := r.contractPlanned(t, 2, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}},
		{Key: "DEV-2"},
		{Key: "DEV-3", Consumes: []string{"api"}},
	})

	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(r.builder.starts) != 0 {
		t.Errorf("%d builds started, want none: every ticket waits on the loop", len(r.builder.starts))
	}
	told := r.told(t)
	if n := strings.Count(told, "circular wait"); n != 1 {
		t.Errorf("inbox says %q, want the loop told once", told)
	}
	for _, want := range []string{"DEV-1 waits for its blocker DEV-2", "DEV-2 waits for its blocker DEV-1", "afm can end none of these waits"} {
		if !strings.Contains(told, want) {
			t.Errorf("inbox says %q, want %q", told, want)
		}
	}
	if got := r.ticket(t, "DEV-3").Waits; !strings.Contains(got, "DEV-1, which writes it, waits for its blocker DEV-2") {
		t.Errorf("DEV-3 waits %q, want the producer's own wait named", got)
	}
}

// A producer held for a blocker, or for a contract of its own, does not
// count as one that may still build: its consumer's wait names why the
// producer waits.
func TestAConsumersWaitNamesWhyItsProducerIsHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2", "DEV-3")
	s, _ := r.contractPlanned(t, 2, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}},
		{Key: "DEV-2", Produces: []string{"db"}, Consumes: []string{"api"}},
		{Key: "DEV-3", Consumes: []string{"db"}},
	})
	l := newLoop()
	for _, k := range []string{"DEV-1", "DEV-2", "DEV-3"} {
		l.known[k] = readyTicket(k)
	}
	l.blocked = map[string]bool{"DEV-1": true}
	l.blockers["DEV-1"] = []string{"DEV-9"}

	if s.contractsFrozen(ctx, l, "DEV-2") || s.contractsFrozen(ctx, l, "DEV-3") {
		t.Fatal("a consumer started with its contract unfrozen")
	}
	for key, want := range map[string]string{
		"DEV-2": "waits for a frozen contract on api: DEV-1, which writes it, waits for its blocker DEV-9",
		"DEV-3": "waits for a frozen contract on db: DEV-2, which writes it, waits for a frozen contract on api",
	} {
		if got := l.awaiting[key]; got != want {
			t.Errorf("%s waits %q, want %q", key, got, want)
		}
	}
	if l.orphans["DEV-2"] || l.orphans["DEV-3"] {
		t.Error("a consumer of a held producer was held for a person; it waits")
	}
}
