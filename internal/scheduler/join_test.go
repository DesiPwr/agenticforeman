package scheduler

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeJoiner places each joining ticket at the end of its plan, as the
// architect would place one touching no surface.
type fakeJoiner struct {
	mu      sync.Mutex
	tickets []plan.Ticket
	asked   []string
	open    map[string][]string // the pull requests open as each joined
}

func newJoiner(keys ...string) *fakeJoiner {
	j := &fakeJoiner{}
	for _, k := range keys {
		j.tickets = append(j.tickets, plan.Ticket{Key: k})
	}
	return j
}

func (j *fakeJoiner) plan() plan.Plan {
	return plan.Derive(nil, j.tickets, nil)
}

func (j *fakeJoiner) Join(_ context.Context, t tracker.Ticket, dependsOn, open []string) (Joined, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.asked = append(j.asked, t.Key)
	if j.open == nil {
		j.open = map[string][]string{}
	}
	j.open[t.Key] = open
	j.tickets = append(j.tickets, plan.Ticket{Key: t.Key, Title: t.Title, DependsOn: dependsOn, JoinedAfter: open})
	return Joined{Plan: j.plan()}, nil
}

func (j *fakeJoiner) openFor(key string) []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.open[key])
}

func (j *fakeJoiner) askedFor() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.asked)
}

// joinRig is a run planned for DEV-1 alone, DEV-1's builder held, so a
// test can file tickets while the run is still building.
func joinRig(t *testing.T, epic string) (*rig, *fakeJoiner, *Scheduler) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.builder.hold = true
	j := newJoiner("DEV-1")
	s := r.planned(t, 2, j.plan())
	s.d.Joiner, s.cfg.Epic = j, epic
	return r, j, s
}

// joinedEvents are the run's joined events, by ticket.
func joinedEvents(t *testing.T, r *rig) map[string]string {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, EventTicketJoined)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range evs {
		out[e.Subject] = e.Body
	}
	return out
}

// Five tickets filed under the epic after
// planning never joined the run. Now a ready one joins at the next poll,
// is placed in the plan, and builds.
func TestATicketFiledUnderTheEpicAfterPlanningJoinsAndBuilds(t *testing.T) {
	t.Parallel()
	r, j, s := joinRig(t, "XY-3508")
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	r.tracker.add(readyTicket("DEV-2"))
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	if got := joinedEvents(t, r)["DEV-2"]; got != "joined the run: filed under XY-3508 after planning" {
		t.Errorf("joined event = %q", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Contains(j.askedFor(), "DEV-2") || r.ticket(t, "DEV-2").State != StateDone {
		t.Errorf("DEV-2 = %q, asked to join %v; want it joined and built", r.ticket(t, "DEV-2").State, j.askedFor())
	}
}

// A new ticket blocked by an unfinished one joins too, is listed as
// waiting for its blocker, and starts once the blocker is done.
func TestABlockedTicketFiledAfterPlanningWaitsForItsBlocker(t *testing.T) {
	t.Parallel()
	r, _, s := joinRig(t, "XY-3508")
	done := runAsync(context.Background(), s)
	started(t, r)
	r.tracker.block(readyTicket("DEV-2"), "DEV-1")
	waitForTicket(t, r, "DEV-2", StateQueued, "waits for its blocker DEV-1")
	if joinedEvents(t, r)["DEV-2"] == "" {
		t.Error("DEV-2 is listed waiting but no joined event was recorded")
	}
	r.tracker.unblock("DEV-2")
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built once DEV-1 was done", got)
	}
}

// A run that takes only its named tickets adds none filed under the epic.
func TestARunOfNamedTicketsAddsNoEpicTicket(t *testing.T) {
	t.Parallel()
	r, j, s := joinRig(t, "")
	done := runAsync(context.Background(), s)
	started(t, r)
	r.tracker.add(readyTicket("DEV-2"))
	passes(t, r, 5)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(j.askedFor()) != 0 || len(joinedEvents(t, r)) != 0 || r.ticket(t, "DEV-2").State != StateHeld {
		t.Errorf("asked to join %v, DEV-2 = %q; want nothing joined and DEV-2 held out of the plan", j.askedFor(), r.ticket(t, "DEV-2").State)
	}
}

// A person adds a ticket by hand, outside the epic: it joins even a run of
// named tickets.
func TestATicketAddedByHandJoinsTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, s := joinRig(t, "")
	r.tracker.add(readyTicket("OPS-7"))
	if _, err := r.store.AppendEvent(ctx, store.Event{RunID: r.runID, Kind: EventTicketAdded, Subject: "OPS-7", Body: "naresh"}); err != nil {
		t.Fatal(err)
	}
	done := runAsync(ctx, s)
	started(t, r)
	waitFor(t, "OPS-7 to join", func() bool { return joinedEvents(t, r)["OPS-7"] != "" })
	if got := joinedEvents(t, r)["OPS-7"]; got != "joined the run: added by hand by naresh" {
		t.Errorf("joined event = %q", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "OPS-7").State; got != StateDone {
		t.Errorf("OPS-7 = %q, want built", got)
	}
}

// A ticket that joined made two finished
// pull requests wait on it. The joiner is told which of the run's pull
// requests are open as it joins, so the plan puts it after them.
func TestAJoiningTicketIsToldThePullRequestsOpenAsItJoins(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-3")
	r.shipper.autoMerge = false
	j := newJoiner("DEV-1", "DEV-3")
	s := r.planned(t, 2, j.plan())
	s.d.Joiner, s.cfg.Epic = j, "XY-3508"
	done := runAsync(context.Background(), s)
	waitFor(t, "both pull requests open", func() bool { return r.inReview("DEV-1") && r.inReview("DEV-3") })
	r.personMerges(t, "DEV-3")
	waitFor(t, "DEV-3 merged", func() bool { return r.ticket(t, "DEV-3").State == StateDone })
	r.tracker.add(readyTicket("DEV-2"))
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	if got := j.openFor("DEV-2"); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("DEV-2 joined with open pull requests %v, want DEV-1's alone: DEV-3's merged", got)
	}
	r.personMerges(t, "DEV-1")
	waitFor(t, "DEV-2 built", func() bool { return r.inReview("DEV-2") })
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
