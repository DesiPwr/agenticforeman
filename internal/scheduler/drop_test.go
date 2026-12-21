package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// askDrop records an operator's afm drop of key, as the server does.
func askDrop(t *testing.T, r *rig, key, reason string) {
	t.Helper()
	body, err := json.Marshal(DropAsked{By: "naresh", Reason: reason})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventDropAsked, Subject: key, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// isDropped waits for key to be dropped, its wait saying want.
func isDropped(t *testing.T, r *rig, key, want string) {
	t.Helper()
	waitFor(t, key+" dropped", func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, key)
		return err == nil && tk.State == StateDropped && strings.Contains(tk.Waits, want)
	})
}

func TestClosedStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status, done string
		closed       bool
	}{
		{"Done", "Done", true},
		{"WONT DO", "Done", true},
		{"Won't Do", "Done", true},
		{"Canceled", "Done", true},
		{"Cancelled", "Done", true},
		{"Duplicate", "Done", true},
		{"Closed", "Done", true},
		{"Shipped", "Shipped", true},
		{"Todo", "Done", false},
		{"In Progress", "Done", false},
		{"Ready for QA", "Done", false},
		{"", "", false},
	}
	for _, tt := range tests {
		if got := ClosedStatus(tt.status, tt.done); got != tt.closed {
			t.Errorf("ClosedStatus(%q, %q) = %v, want %v", tt.status, tt.done, got, tt.closed)
		}
	}
}

// A ticket was held with afm hold, then closed as WONT DO
// in the tracker. The run's next sync drops it, saying the tracker's
// status, and the run goes on and ends with it out.
func TestATicketClosedInTheTrackerLeavesItsRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	<-r.builder.startedCh
	waitForTicket(t, r, "DEV-2", StateQueued, WaitBuilder)
	askHold(t, r, "DEV-2", "not needed yet")
	isHeldByOperator(t, r, "DEV-2", "not needed yet")

	if err := r.tracker.MoveTo(ctx, "DEV-2", "WONT DO"); err != nil {
		t.Fatal(err)
	}
	isDropped(t, r, "DEV-2", "WONT DO")
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if builderTook(r, "DEV-2") {
		t.Error("a builder started for DEV-2 after it was closed in the tracker")
	}
	if tk := r.ticket(t, "DEV-2"); tk.State != StateDropped {
		t.Errorf("DEV-2 = %q, want dropped", tk.State)
	}
}

// afm drop takes a queued ticket out of a running run by hand, recording
// who and why, and leaves it in the tracker's ready state.
func TestDroppingAQueuedTicketTakesItOutOfTheRun(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.builder.hold = true
	s := r.scheduler(t, 1)
	planned(s, "DEV-1", "DEV-2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	<-r.builder.startedCh
	waitForTicket(t, r, "DEV-2", StateQueued, WaitBuilder)

	askDrop(t, r, "DEV-2", "superseded by DEV-9")
	isDropped(t, r, "DEV-2", "dropped by naresh: superseded by DEV-9")
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if builderTook(r, "DEV-2") {
		t.Error("a builder started for DEV-2 after the operator dropped it")
	}
	if got := r.tracker.stateOf("DEV-2"); got != "Todo" {
		t.Errorf("DEV-2 in the tracker = %q, want Todo: a dropped ticket is ready for another run", got)
	}
	if cs := r.tracker.commentsOn("DEV-2"); len(cs) > 0 {
		t.Errorf("comments on DEV-2 = %q, want none", cs)
	}
	evs, err := r.store.ListKindEvents(ctx, r.runID, EventDropped)
	if err != nil || len(evs) != 1 || evs[0].Subject != "DEV-2" || !strings.Contains(evs[0].Body, `"by":"naresh"`) {
		t.Errorf("drop events = %+v, %v; want one for DEV-2 saying who", evs, err)
	}
}

// openDrops are the open decisions on dropping key.
func openDrops(t *testing.T, r *rig, key string) []store.PersonDecision {
	t.Helper()
	ds, err := r.store.RepoOpenPersonDecisions(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.PersonDecision
	for _, d := range ds {
		if strings.HasPrefix(d.Question, DropQuestion) && len(d.Tickets) == 1 && d.Tickets[0] == key {
			out = append(out, d)
		}
	}
	return out
}

// A ticket with an open pull request is not dropped silently, whether the
// tracker closed it or an operator asked: afm asks once in the inbox, and
// drops it only when the answer says so.
func TestATicketWithAnOpenPRIsAskedAboutNotDropped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateHeld, Branch: "afm/dev-1", PR: 7, Waits: "held by naresh: x"}, "")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateHeld, Branch: "afm/dev-2", PR: 8, Waits: "held by naresh: y"}, "")
	if err := r.tracker.MoveTo(ctx, "DEV-1", "Canceled"); err != nil {
		t.Fatal(err)
	}
	askDrop(t, r, "DEV-2", "superseded")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	l := newLoop()
	for range 2 {
		s.syncClosed(ctx, l)
		s.takeDrops(ctx, l)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if tk := r.ticket(t, key); tk.State != StateHeld {
			t.Errorf("%s = %q, want still held until a person answers", key, tk.State)
		}
		if ds := openDrops(t, r, key); len(ds) != 1 {
			t.Errorf("open drop decisions on %s = %+v, want one", key, ds)
		}
	}
	d := openDrops(t, r, "DEV-1")[0]
	if !strings.Contains(d.Question, "Canceled") || !strings.Contains(d.Question, "#7") {
		t.Errorf("question = %q, want the tracker's status and the pull request", d.Question)
	}

	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	keep := openDrops(t, r, "DEV-2")[0]
	if _, err := decision.Answer(ctx, r.store, keep.ID, "2", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyDrops(ctx, l)
	s.syncClosed(ctx, l)
	s.takeDrops(ctx, l)
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDropped || tk.PR != 7 {
		t.Errorf("DEV-1 = %q PR %d, want dropped with its pull request kept", tk.State, tk.PR)
	}
	if tk := r.ticket(t, "DEV-2"); tk.State != StateHeld {
		t.Errorf("DEV-2 = %q, want kept held: the answer kept it", tk.State)
	}
	if ds := openDrops(t, r, "DEV-2"); len(ds) != 0 {
		t.Errorf("DEV-2 was asked about again: %+v", ds)
	}
}

// answeredDrop files afm's question on dropping key and answers it drop.
func answeredDrop(t *testing.T, r *rig, s *Scheduler, key string) {
	t.Helper()
	ctx := context.Background()
	s.askDrop(ctx, store.Ticket{Key: key, PR: 7}, "it was closed in the tracker as Done", DropAsked{Status: "Done"})
	d := openDrops(t, r, key)[0]
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
}

// A drop answered after its ticket was resumed is not carried out while
// the ticket builds, which would end its leases under a running builder; it
// is tried again once the build ends, and left as it is when the ticket
// has moved past held by then.
func TestADropAnswerLeavesATicketThatMovedOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateBuilding, Branch: "afm/dev-1", PR: 7}, "")
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	answeredDrop(t, r, s, "DEV-1")
	l := newLoop()
	l.inflight["DEV-1"] = true
	s.applyDrops(ctx, l)
	if tk := r.ticket(t, "DEV-1"); tk.State != StateBuilding {
		t.Fatalf("DEV-1 = %q, want still building: a drop never ends a running build", tk.State)
	}
	if ds, err := r.store.RepoUnappliedPersonDecisions(ctx, r.runID); err != nil || len(ds) != 1 {
		t.Fatalf("unapplied decisions = %+v, %v; want the drop kept for after the build", ds, err)
	}

	delete(l.inflight, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "afm/dev-1", PR: 7}, "")
	s.applyDrops(ctx, l)
	if tk := r.ticket(t, "DEV-1"); tk.State != StateReview {
		t.Errorf("DEV-1 = %q, want left in review: it moved past held", tk.State)
	}
	if ds, err := r.store.RepoUnappliedPersonDecisions(ctx, r.runID); err != nil || len(ds) != 0 {
		t.Errorf("unapplied decisions = %+v, %v; want the drop marked applied", ds, err)
	}
}

// afm status shows a ticket closed in the tracker as dropped, with the
// tracker's status.
func TestStatusShowsADroppedTicketWithTheTrackersStatus(t *testing.T) {
	t.Parallel()
	got := FormatStatus(store.Run{ID: 19, State: store.RunRunning},
		[]store.Ticket{{Key: "XY-4688", State: StateDropped, Waits: ClosedWaits("WONT DO")}}, time.Now())
	if !strings.Contains(got, "XY-4688  dropped") || !strings.Contains(got, "closed in the tracker as WONT DO") {
		t.Errorf("status = %q, want XY-4688 dropped, closed in the tracker as WONT DO", got)
	}
}

// A dropped ticket stays out when the run is continued.
func TestContinuingKeepsADroppedTicketOut(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateDropped, Waits: ClosedWaits("WONT DO")}, "")
	s := r.scheduler(t, 1)
	planned(s, "DEV-1")
	l := newLoop()
	s.carryOn(context.Background(), l)
	if !l.seen["DEV-1"] {
		t.Error("DEV-1 would be listed and built again, want it kept out")
	}
}
