package scheduler

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fleetOf is a fake pool of workers whose busy slots grow as tickets are
// placed on them, as live leases make them grow on the conductor.
type fleetOf struct {
	slots map[string]int
	busy  map[string]int
	base  map[string]Candidate
	names []string
}

func (f *fleetOf) Candidates(context.Context, tracker.Ticket) (Need, []Candidate, error) {
	out := make([]Candidate, 0, len(f.names))
	for _, n := range f.names {
		c := f.base[n]
		c.Busy, c.FreeSlots = f.busy[n], f.slots[n]-f.busy[n]
		out = append(out, c)
	}
	return Need{Repo: "acme/web", Expected: 45 * time.Minute}, out, nil
}

// mixedFleet is ten workers whose figures differ the way real ones do:
// some warm, some with more memory, Docker room or idle CPU, some on a
// slower link, with between three and eight slots, fifty in all.
func mixedFleet() *fleetOf {
	f := &fleetOf{slots: map[string]int{}, busy: map[string]int{}, base: map[string]Candidate{}}
	slots := []int{8, 6, 6, 5, 5, 5, 4, 4, 4, 3}
	for i, n := range slots {
		name := fmt.Sprintf("w%02d", i+1)
		f.names = append(f.names, name)
		f.slots[name] = n
		f.base[name] = Candidate{Machine: name, Warm: i%3 == 0, ImagesBuilt: i%4 == 0,
			FreeMemoryMB: 2048 + 1024*(i%5), DockerRoomMB: 4096 + 2048*(i%3), CPUIdle: float64(30 + 7*i),
			Usage: 0.1 + 0.05*float64(i%4), RoundTripMS: 5 + 20*(i%4)}
	}
	return f
}

// idle counts the workers building nothing.
func (f *fleetOf) idle() int {
	n := 0
	for _, name := range f.names {
		if f.busy[name] == 0 {
			n++
		}
	}
	return n
}

// Fifty tickets over ten workers with mixed figures are spread
// over all of them by score, never piled onto one while others sit idle
// and roomy.
func TestPlacementSpreadsFiftyTicketsOverTenWorkers(t *testing.T) {
	t.Parallel()
	f := mixedFleet()
	s := Scored{Machines: f, Now: func() time.Time { return scoreNow }}
	for i := range 50 {
		idle := f.idle()
		p, err := s.Place(context.Background(), tracker.Ticket{Key: fmt.Sprintf("T-%d", i)})
		if err != nil {
			t.Fatalf("ticket %d: %v", i, err)
		}
		// While any worker is idle, none is given a third ticket: load
		// weighs more than any one figure.
		if idle > 0 && f.busy[p.Machine] >= 2 {
			t.Fatalf("ticket %d went to %s holding %d while %d workers were idle: %s", i, p.Machine, f.busy[p.Machine], idle, p.Why)
		}
		if f.busy[p.Machine] >= f.slots[p.Machine] {
			t.Fatalf("ticket %d went to %s past its %d slots", i, p.Machine, f.slots[p.Machine])
		}
		f.busy[p.Machine]++
	}
	for _, n := range f.names {
		if f.busy[n] != f.slots[n] {
			t.Errorf("%s holds %d of its %d slots after fifty tickets", n, f.busy[n], f.slots[n])
		}
	}
}

// The first ten tickets go one to each worker: equally loaded, the best
// figures win, and each next ticket goes to an idle one.
func TestPlacementGivesEachIdleWorkerATicketFirst(t *testing.T) {
	t.Parallel()
	f := mixedFleet()
	s := Scored{Machines: f, Now: func() time.Time { return scoreNow }}
	seen := map[string]bool{}
	for i := range 10 {
		p, err := s.Place(context.Background(), tracker.Ticket{Key: fmt.Sprintf("T-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if seen[p.Machine] {
			t.Fatalf("ticket %d went to %s a second time while others were idle", i, p.Machine)
		}
		seen[p.Machine] = true
		f.busy[p.Machine]++
	}
}

// The reason names the runner-up and by how much it lost, and with many
// machines it stays one line: the others are counted, not each named.
func TestPlacementReasonNamesTheRunnerUp(t *testing.T) {
	t.Parallel()
	cands := make([]Candidate, 0, 12)
	for i := range 12 {
		c := roomy(fmt.Sprintf("w%02d", i+1))
		c.FreeMemoryMB -= 256 * i
		cands = append(cands, c)
	}
	cands[11].FreeSlots = 0
	p, _, err := Score(scoreNow, Need{Repo: "acme/web", Expected: 45 * time.Minute}, cands)
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "w01" {
		t.Fatalf("placed on %s; want w01", p.Machine)
	}
	if !regexp.MustCompile(`the runner-up was w02, scoring [0-9.]+ against [0-9.]+`).MatchString(p.Why) {
		t.Errorf("why %q does not name the runner-up w02 with both scores", p.Why)
	}
	if !strings.Contains(p.Why, "9 more ranked lower") || !strings.Contains(p.Why, "w12 was ruled out: it has no free slot") {
		t.Errorf("why %q does not count the others and say why w12 was ruled out", p.Why)
	}
	if strings.Contains(p.Why, "w05") {
		t.Errorf("why %q names a machine that only ranked lower", p.Why)
	}
}

// A busy slot counts against a machine: of two alike, the one already
// building loses, even when it alone has its repo cloned.
func TestABusyMachineLosesToAnIdleOne(t *testing.T) {
	t.Parallel()
	busy := roomy("busy")
	busy.Busy, busy.Warm = 1, true
	p, _, err := Score(scoreNow, Need{Repo: "acme/web"}, []Candidate{busy, roomy("idle")})
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "idle" {
		t.Fatalf("placed on %s: %s", p.Machine, p.Why)
	}
	if !strings.Contains(p.Why, "the runner-up was busy") || !strings.Contains(p.Why, "1 ticket building") {
		t.Errorf("why %q does not say the runner-up was busy building", p.Why)
	}
}

// A run handing tickets to workers (Remote, no WorkerFree) counts those it
// placed on each and is building as busy, before the worker's lease or
// report says so, so two placed back to back go to two workers.
func TestTicketsTheRunPlacedCountAsBusy(t *testing.T) {
	t.Parallel()
	cands := withRoom([]Candidate{roomy("w1"), roomy("w2")}, Room{Placed: map[string]int{"w1": 1}})
	if cands[0].Busy != 1 || cands[0].FreeSlots != 1 || cands[1].Busy != 0 || cands[1].FreeSlots != 2 {
		t.Fatalf("candidates = %+v; want w1 1 busy and 1 free, w2 as it was", cands)
	}
	p, _, err := Score(scoreNow, Need{Repo: "acme/web"}, cands)
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "w2" {
		t.Errorf("placed on %s: %s; want w2", p.Machine, p.Why)
	}
	// What the worker already reports busy is not counted twice.
	reported := roomy("w1")
	reported.Busy, reported.FreeSlots = 1, 1
	if c := withRoom([]Candidate{reported}, Room{Placed: map[string]int{"w1": 1}})[0]; c.Busy != 1 || c.FreeSlots != 1 {
		t.Errorf("w1 = %+v; want 1 busy, 1 free", c)
	}
}

// The conductor's busy builders count against it as a worker's slots do,
// so it does not take every ticket while idle workers wait.
func TestTheConductorsBusyBuildersCountAgainstIt(t *testing.T) {
	t.Parallel()
	cands := withRoom([]Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true}, roomy("w1")},
		Room{ConductorFree: 2, ConductorBusy: 1, WorkerFree: map[string]int{"w1": 2}})
	if cands[0].Busy != 1 || cands[0].FreeSlots != 2 {
		t.Fatalf("conductor = %+v; want 1 busy, 2 free", cands[0])
	}
	p, _, err := Score(scoreNow, Need{Repo: "acme/web"}, cands)
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != "w1" {
		t.Errorf("placed on %s: %s; want the idle worker", p.Machine, p.Why)
	}
}
