package scheduler

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A CI or review fix round on an open pull request that waited for
// a builder takes the next one free, ahead of a ready ticket with no pull
// request, without anyone marking it first.
func TestAFixRoundWaitingForABuilderTakesTheNextOneAheadOfANewTicket(t *testing.T) {
	t.Parallel()
	for name, ask := range map[string]func(*Scheduler, context.Context, *loop, string) bool{
		"CI fix":     (*Scheduler).mayFixCI,
		"review fix": (*Scheduler).mayFix,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-3")
			s := r.scheduler(t, 1)
			if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateReview, Branch: "afm/dev-1", PR: 5}); err != nil {
				t.Fatal(err)
			}
			l := newLoop()
			l.waiting["DEV-1"] = waitingPR{pr: 5, t: readyTicket("DEV-1")}
			l.inflight["DEV-2"] = true
			if ask(s, ctx, l, "DEV-1") {
				t.Fatal("the fix round started with every builder busy")
			}
			// DEV-2's build ends, freeing the one builder, and the run lists
			// ready tickets before it next reads CI and reviews.
			delete(l.inflight, "DEV-2")
			queued := s.startReady(ctx, l, []tracker.Ticket{readyTicket("DEV-3")})
			if l.inflight["DEV-3"] || !queued["DEV-3"] {
				t.Fatalf("DEV-3 took the builder the fix round waited for (building %v, queued %v)", l.inflight["DEV-3"], queued)
			}
			if !ask(s, ctx, l, "DEV-1") {
				t.Fatal("the fix round did not take the free builder")
			}
		})
	}
}

// A fix round that waits for something other than a builder keeps none
// back: here it waits for capacity, so a new ticket that can start does.
func TestAFixRoundWaitingForCapacityLeavesTheBuilderToANewTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-3")
	memory := capacity.Verdict{Check: capacity.CheckMemory, Reason: "free memory would be 900 MiB"}
	s := r.withCapacity(t, 1, &fakeCapacity{verdicts: []capacity.Verdict{memory}})
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5, t: readyTicket("DEV-1")}
	l.inflight["DEV-2"] = true
	if s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatal("the fix round started with every builder busy")
	}
	delete(l.inflight, "DEV-2")
	if s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatal("the fix round started with no room")
	}
	if n := l.fixesWaitingForABuilder(); n != 0 {
		t.Fatalf("a fix round held for capacity keeps %d builders back", n)
	}
	queued := s.startReady(ctx, l, []tracker.Ticket{readyTicket("DEV-3")})
	defer func() {
		close(r.builder.release)
		for range l.inflight {
			<-l.results
		}
	}()
	if !l.inflight["DEV-3"] || queued["DEV-3"] {
		t.Fatalf("DEV-3 did not take the builder a fix round held for capacity left free (queued %v)", queued)
	}
}

// keyedPlacement places each ticket on the machine named for it, the
// conductor otherwise.
type keyedPlacement map[string]string

func (p keyedPlacement) Place(_ context.Context, t tracker.Ticket) (Place, error) {
	return Place{Machine: cmp.Or(p[t.Key], Conductor), Why: "test"}, nil
}

// A ticket held for capacity does not keep the next ticket that
// can start from starting: DEV-1 must build on the conductor, which has no
// room, and DEV-2 after it is placed on a worker with a free slot.
func TestATicketHeldForCapacityLetsTheNextThatCanStartGoFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	w := newWorkers(r.shipper, map[string]int{"ann-mbp": 1})
	r.workers = w
	r.placement = keyedPlacement{"DEV-2": "ann-mbp"}
	docker := capacity.Verdict{Check: capacity.CheckDocker, Reason: "Docker would have 0 B left after this ticket's stack"}
	s := r.withCapacity(t, 1, &fakeCapacity{verdicts: slices.Repeat([]capacity.Verdict{docker}, 100)})
	l := newLoop()
	s.startReady(ctx, l, []tracker.Ticket{readyTicket("DEV-1"), readyTicket("DEV-2")})
	defer func() {
		close(w.release)
		for range l.inflight {
			<-l.results
		}
	}()
	if l.inflight["DEV-1"] {
		t.Fatal("DEV-1 started with no room on the conductor")
	}
	if !l.roomWait["DEV-1"] {
		t.Error("DEV-1 is not recorded as waiting for capacity")
	}
	if !l.inflight["DEV-2"] || l.onWorker["DEV-2"] != "ann-mbp" {
		t.Fatalf("DEV-2 did not start on the free worker behind DEV-1's capacity wait (building %v, on %q)",
			l.inflight["DEV-2"], l.onWorker["DEV-2"])
	}
}

// A weekly-cap stop is not a capacity wait: once it stops the run, no
// ticket after it starts, not even one placed on a worker with a free slot.
func TestAWeeklyCapStopStartsNoWorkerTicketAfterIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	w := newWorkers(r.shipper, map[string]int{"ann-mbp": 1})
	r.workers = w
	r.placement = keyedPlacement{"DEV-2": "ann-mbp"}
	weekly := capacity.Verdict{Check: capacity.CheckWeekly, Stop: true, Reason: "weekly 96%"}
	s := r.withCapacity(t, 1, &fakeCapacity{verdicts: slices.Repeat([]capacity.Verdict{weekly}, 100)})
	l := newLoop()
	s.startReady(ctx, l, []tracker.Ticket{readyTicket("DEV-1"), readyTicket("DEV-2")})
	defer func() {
		close(w.release)
		for range l.inflight {
			<-l.results
		}
	}()
	if !errors.Is(l.stopErr, ErrWeeklyCap) {
		t.Fatalf("stopErr = %v, want ErrWeeklyCap", l.stopErr)
	}
	if l.inflight["DEV-1"] || l.inflight["DEV-2"] {
		t.Fatalf("building DEV-1 %v, DEV-2 %v after the weekly cap stopped the run; want neither", l.inflight["DEV-1"], l.inflight["DEV-2"])
	}
}

// A capacity check passed by a ticket that then does not start
// (its surface is leased to another) counts no stack as starting, so the
// next ticket is not refused room for a stack that never ran.
func TestACheckPassedByATicketThatDidNotStartCountsNoStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"api/**"}}, {Name: "web", Paths: []string{"web/**"}}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Produces: []string{"web"}}}, nil)
	s := r.planned(t, 2, p)
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces, "DEV-9": store.RelProduces})
	r.surface(t, "web", map[string]string{"DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-9"); err != nil {
		t.Fatal(err)
	}
	c := &fakeCapacity{}
	s.d.Capacity = c
	l := newLoop()
	s.startReady(ctx, l, []tracker.Ticket{readyTicket("DEV-1"), readyTicket("DEV-2")})
	defer func() {
		close(r.builder.release)
		for range l.inflight {
			<-l.results
		}
	}()
	if l.inflight["DEV-1"] || !l.inflight["DEV-2"] {
		t.Fatalf("building DEV-1 %v, DEV-2 %v; want DEV-2 alone, DEV-1 waiting for its surface", l.inflight["DEV-1"], l.inflight["DEV-2"])
	}
	if got := c.asked(); len(got) != 2 || got[1][1] != 0 {
		t.Fatalf("capacity asked %v; want DEV-2's check to count no start for DEV-1, which did not start", got)
	}
}
