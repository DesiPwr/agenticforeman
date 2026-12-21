package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// pin pins key to machine, as afm resume --on does.
func pin(t *testing.T, r *rig, key, machine string) {
	t.Helper()
	if err := r.store.PinTicket(context.Background(), store.Pin{Ticket: key, Machine: machine, By: "ann"}); err != nil {
		t.Fatal(err)
	}
}

// waitsFor waits until key is queued with a reason naming machine, and
// returns the reason.
func waitsFor(t *testing.T, r *rig, key, machine string) string {
	t.Helper()
	var got store.Ticket
	deadline := time.Now().Add(waitLimit)
	for {
		tk, err := r.store.GetTicket(context.Background(), r.runID, key)
		if err == nil && tk.State == StateQueued && strings.Contains(tk.Waits, machine) {
			return tk.Waits
		}
		got = tk
		if time.Now().After(deadline) {
			t.Fatalf("%s = %q waiting %q; want queued, waiting for %s", key, got.State, got.Waits, machine)
		}
		// Polls state, as waitFor does, so it cannot race.
		time.Sleep(5 * time.Millisecond)
	}
}

// A ticket pinned to a worker builds there although the conductor, warm
// and free, scores higher, and the record says it was pinned.
func TestAPinnedTicketBuildsOnItsMachineThoughAnotherScoresHigher(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1, "bo-mini": 1})
	pin(t, r, "DEV-1", "bo-mini")
	done := runAsync(context.Background(), r.scheduler(t, 1))
	workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := w.on("DEV-1"); got != "bo-mini" || len(r.builder.starts) != 0 {
		t.Errorf("DEV-1 built on %q with %d conductor builds; want bo-mini alone", got, len(r.builder.starts))
	}
	evs := placedEvents(t, r)
	if len(evs) != 1 {
		t.Fatalf("placed = %+v; want one", evs)
	}
	if p := decodePlaced(t, evs[0].Body); p.Machine != "bo-mini" || !strings.Contains(p.Why, "pinned") || !strings.Contains(p.Why, "ann") {
		t.Errorf("placed = %+v; want bo-mini, saying ann pinned it there", p)
	}
}

// A ticket pinned to the conductor builds there although a worker is free
// and the conductor is not the placement's choice.
func TestATicketPinnedToTheConductorBuildsThere(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.placement = workerPlacement{}
	w := newWorkers(r.shipper, map[string]int{"ann-mbp": 1})
	close(w.release)
	r.workers = w
	pin(t, r, "DEV-1", Conductor)
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || r.workers.(*fakeWorkers).on("DEV-1") != "" {
		t.Errorf("conductor builds = %d, worker %q; want the conductor alone", len(r.builder.starts), r.workers.(*fakeWorkers).on("DEV-1"))
	}
}

// A ticket whose pinned worker is offline waits, saying so and naming it,
// while the conductor stays free; once the worker comes online, it starts
// there.
func TestAPinnedTicketWaitsForItsOfflineMachineThenStartsThere(t *testing.T) {
	t.Parallel()
	{
		r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
		w.setSlots(map[string]int{})
		pin(t, r, "DEV-1", "ann-mbp")
		done := runAsync(context.Background(), r.scheduler(t, 1))
		if why := waitsFor(t, r, "DEV-1", "ann-mbp"); !strings.HasPrefix(why, WaitPinned) {
			t.Errorf("DEV-1 waits %q; want it to begin %q", why, WaitPinned)
		}
		passes(t, r, 3)
		if len(r.builder.startedCh)+len(w.started) != 0 {
			t.Fatal("DEV-1 started while its pinned worker was offline")
		}
		w.setSlots(map[string]int{"ann-mbp": 1})
		workerStarted(t, w)
		close(w.release)
		close(r.builder.release)
		if err := finish(t, done); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if w.on("DEV-1") != "ann-mbp" || len(r.builder.starts) != 0 {
			t.Errorf("DEV-1 built on %q, %d conductor builds; want ann-mbp alone", w.on("DEV-1"), len(r.builder.starts))
		}
	}
}

// A ticket whose pinned worker has every slot busy waits, naming it, while
// the conductor stays free; once the slot frees, it starts there.
func TestAPinnedTicketWaitsForItsFullMachineThenStartsThere(t *testing.T) {
	t.Parallel()
	{
		r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
		pin(t, r, "DEV-1", "ann-mbp")
		pin(t, r, "DEV-2", "ann-mbp")
		done := runAsync(context.Background(), r.scheduler(t, 1))
		first := workerStarted(t, w)
		second := map[string]string{"DEV-1": "DEV-2", "DEV-2": "DEV-1"}[first]
		waitsFor(t, r, second, "ann-mbp")
		passes(t, r, 3)
		if len(r.builder.startedCh)+len(w.started) != 0 {
			t.Fatalf("%s started while its pinned worker was full", second)
		}
		close(w.release)
		if got := workerStarted(t, w); got != second {
			t.Errorf("worker started %s; want %s once the slot freed", got, second)
		}
		close(r.builder.release)
		if err := finish(t, done); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(r.builder.starts) != 0 || w.on(second) != "ann-mbp" {
			t.Errorf("%s on %q with %d conductor builds; want both on ann-mbp", second, w.on(second), len(r.builder.starts))
		}
	}
}

// Removing a pin gives the choice back to placement: a ticket waiting for
// its offline pinned worker builds on the conductor, placement's choice.
func TestUnpinningGivesTheChoiceBackToPlacement(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{})
	pin(t, r, "DEV-1", "ann-mbp")
	done := runAsync(context.Background(), r.scheduler(t, 1))
	waitsFor(t, r, "DEV-1", "ann-mbp")
	if err := r.store.UnpinTicket(context.Background(), "DEV-1"); err != nil {
		t.Fatal(err)
	}
	if got := started(t, r); got != "DEV-1" {
		t.Errorf("conductor started %s; want DEV-1", got)
	}
	close(r.builder.release)
	close(w.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Every turn of a ticket pinned to a worker runs there: its build and
// review ran on the worker, so the conductor never reviewed it, and the
// CI fix round on its pull request is handed to the worker too. While the
// worker is offline the round waits, naming it, and once it is back the
// round builds there, never on the conductor.
func TestTheTurnsOfATicketPinnedToAWorkerRunOnIt(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	r.shipper.autoMerge = false
	pin(t, r, "DEV-1", "ann-mbp")
	// The worker goes offline as its first build starts.
	w.onBuild = func(f *fakeWorkers, key string) {
		if f.builds[key] == 1 {
			f.slots = map[string]int{}
		}
	}
	close(w.release)
	s := r.scheduler(t, 1)
	s.d.CI = &fakeCI{statuses: []github.CIStatus{failedOn("h1", 7, "--- FAIL: TestA\n    a_test.go:12: want 1, got 2", "internal/a.go", "internal/a_test.go")}}
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	waitFor(t, "the CI fix round waiting for ann-mbp", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, "DEV-1")
		return err == nil && strings.HasPrefix(tk.Waits, CIFixWaits) && strings.Contains(tk.Waits, "ann-mbp")
	})
	passes(t, r, 3)
	if n := w.buildsOf("DEV-1"); n != 1 {
		t.Fatalf("DEV-1 built %d times on ann-mbp while it was offline; want its first build alone", n)
	}
	w.setSlots(map[string]int{"ann-mbp": 1})
	waitFor(t, "the CI fix round on ann-mbp", func() bool { return w.buildsOf("DEV-1") >= 2 })
	cancel()
	close(r.builder.release)
	_ = finish(t, done)
	r.gate.mu.Lock()
	reviews := r.gate.runs["DEV-1"]
	r.gate.mu.Unlock()
	if len(r.builder.starts) != 0 || len(r.resumes()) != 0 || reviews != 0 {
		t.Errorf("on the conductor: %d builds, %d resumes, %d reviews; want none, every turn on ann-mbp",
			len(r.builder.starts), len(r.resumes()), reviews)
	}
}

// MayTake judges one machine by placement's own checks: one over its plan
// usage or with no slot left in the run says why, one not among the
// candidates is not online, and one that may build says nothing.
func TestScoredSaysWhyAPinnedMachineCannotTakeATicket(t *testing.T) {
	t.Parallel()
	hot := roomy("bo-mini")
	hot.Usage = 0.9
	s := Scored{Machines: fakeMachines{need: Need{Repo: "acme/web"}, cands: []Candidate{roomy(Conductor), roomy("ann-mbp"), hot}}}
	room := Room{ConductorFree: 1, WorkerFree: map[string]int{"ann-mbp": 1, "bo-mini": 1}}
	for _, tt := range []struct {
		machine string
		room    Room
		want    string
	}{
		{"ann-mbp", room, ""},
		{"bo-mini", room, "plan usage 90%"},
		{"ann-mbp", Room{ConductorFree: 1, WorkerFree: map[string]int{}}, "no free slot"},
		{"cy-air", room, "not online"},
		{Conductor, Room{WorkerFree: map[string]int{}}, "no free slot"},
	} {
		why, err := s.MayTake(context.Background(), tracker.Ticket{Key: "DEV-1"}, tt.room, tt.machine)
		if err != nil || (tt.want == "") != (why == "") || !strings.Contains(why, tt.want) {
			t.Errorf("%s: why = %q, %v; want %q", tt.machine, why, err, tt.want)
		}
	}
}

// A worker that refuses the ticket pinned to it leaves it stalled, saying
// so, never built on the conductor as an unpinned ticket would be.
func TestATicketItsPinnedWorkerRefusesIsNotBuiltElsewhere(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	w.buildErr = fmt.Errorf("%w: ann-mbp has pack p2 and the conductor pack p1", ErrWorkerRefused)
	close(w.release)
	close(r.builder.release)
	pin(t, r, "DEV-1", "ann-mbp")
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Errorf("conductor builds = %d; want none, DEV-1 is pinned to ann-mbp", len(r.builder.starts))
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled && got != StateHeld {
		t.Errorf("DEV-1 = %q; want stalled or held after its pinned worker refused it", got)
	}
}

// A usage move never takes a pinned ticket's turn
// elsewhere. Pinned to a conductor over the plan usage limit, its review
// fix round waits for the conductor, naming it, and starts there once the
// conductor is under the limit again.
func TestAUsageMoveLeavesATicketPinnedToTheConductorWaitingForIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l, w, m := usageMoveRig(t, map[string]float64{Conductor: 0.85, "ann-mbp": 0.2})
	pin(t, r, "DEV-1", Conductor)
	if s.mayFix(ctx, l, "DEV-1") {
		t.Fatal("the review fix round may start on a pinned conductor over the limit")
	}
	if _, ok := l.waiting["DEV-1"]; !ok || l.moved["DEV-1"] != nil || w.on("DEV-1") != "" {
		t.Fatalf("the pinned ticket's turn moved to %q for plan usage", w.on("DEV-1"))
	}
	if why := l.awaiting["DEV-1"]; !strings.HasPrefix(why, WaitPinned+" conductor") || !strings.Contains(why, "85%") {
		t.Errorf("the round waits %q, want its pinned conductor named with its usage", why)
	}
	m.set(Conductor, 0.5)
	if !s.mayFix(ctx, l, "DEV-1") {
		t.Errorf("the round still waits (%q) once the conductor is under the limit", l.awaiting["DEV-1"])
	}
}

// A round on the open pull request of a ticket pinned to a worker, taken
// back from that worker or refused by it, stalls keeping the branch and
// pull request it was on, and records no move to the conductor, where the
// pinned ticket never goes.
func TestAPinnedRoundTheWorkerGivesBackKeepsItsPullRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"taken back", fmt.Errorf("%w: lease 7 was taken back: the worker never took it", ErrTakenBack)},
		{"refused", fmt.Errorf("%w: ann-mbp has pack p2 and the conductor pack p1", ErrWorkerRefused)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
			w.buildErr = tc.err
			close(w.release)
			pin(t, r, "DEV-1", "ann-mbp")
			s := r.scheduler(t, 1)
			c := &carried{run: r.runID, branch: "afm/dev-1", pr: 12, attempt: 2, round: "Fix the failing test."}
			res := s.refusedPinned(ctx, s.buildOnWorker(ctx, "ann-mbp", tracker.Ticket{Key: "DEV-1"}, c))
			if res.refusedOn != "" || res.err == nil {
				t.Fatalf("result refusedOn %q, err %v; want a stall, not a build elsewhere", res.refusedOn, res.err)
			}
			tk := r.ticket(t, "DEV-1")
			if tk.State != StateStalled || tk.Branch != "afm/dev-1" || tk.PR != 12 {
				t.Errorf("DEV-1 = %q on %q PR %d; want stalled on afm/dev-1 PR 12", tk.State, tk.Branch, tk.PR)
			}
			if moved := lastMoved(t, r, "DEV-1"); moved != nil {
				t.Errorf("moved = %+v; want no move, DEV-1 is pinned to ann-mbp", moved)
			}
		})
	}
}
