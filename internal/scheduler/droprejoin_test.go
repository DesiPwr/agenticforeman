package scheduler

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// backlogTracker files tickets in Backlog, outside the run's ready state,
// as a tracker whose new tickets land in triage does.
type backlogTracker struct {
	*filingTracker
}

func (f *backlogTracker) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	t, err := f.filingTracker.Create(ctx, nt)
	if err == nil {
		err = f.MoveTo(ctx, t.Key, "Backlog")
	}
	return t, err
}

// fileAndDrop runs a run that files DEV-2 from an applied ticket request,
// in Backlog so it waits outside the plan, and has the operator drop it,
// which moves it to the ready state where a join finds it, then polls
// further.
func fileAndDrop(t *testing.T) (*rig, *fakeJoiner, chan error) {
	t.Helper()
	ctx := context.Background()
	r, j, s := joinRig(t, "")
	ft := &backlogTracker{&filingTracker{fakeTracker: r.tracker}}
	s.d.Tracker, s.d.Decisions = ft, r.store
	d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: exportSummary,
		Description: "Statements need an export.\n\n" + criteria, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	done := runAsync(ctx, s)
	started(t, r)
	adder := fmt.Sprintf("%s%d", requestAdder, d.ID)
	waitForTicket(t, r, "DEV-2", StateQueued, NotJoiningWaits(adder, "the tracker does not list it in \"Todo\""))
	askDrop(t, r, "DEV-2", "not wanted in this run")
	// The drop's event, not its state: the bug took it back at once. The
	// drop moves it to the ready state just after writing its event.
	waitFor(t, "DEV-2 dropped and moved to Todo", func() bool {
		evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-2", EventDropped)
		return err == nil && len(evs) == 1 && r.tracker.stateOf("DEV-2") == "Todo"
	})
	passes(t, r, 5)
	return r, j, done
}

// afm filed a ticket from a ticket
// request decision, the operator dropped it, and 0.4 seconds later the
// run took it back in through the ticket request's join, then built it. A
// dropped ticket stays out of the run, however it was added.
func TestADroppedTicketFiledByARequestStaysDropped(t *testing.T) {
	t.Parallel()
	r, j, done := fileAndDrop(t)
	if got := r.ticket(t, "DEV-2"); got.State != StateDropped {
		t.Errorf("DEV-2 = %q waiting %q after more polls, want it still dropped", got.State, got.Waits)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if slices.Contains(j.askedFor(), "DEV-2") || builderTook(r, "DEV-2") {
		t.Errorf("asked to join %v, DEV-2 built %v; want a dropped ticket never placed nor built", j.askedFor(), builderTook(r, "DEV-2"))
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDropped {
		t.Errorf("DEV-2 = %q at the run's end, want dropped", got)
	}
}

// A ticket the tracker closed, or a person dropped by answering a drop
// decision, stays out as one the operator dropped does; afm adding it again
// does not bring it back, a person naming it after the drop does.
func TestADroppedTicketStaysOutUntilAPersonAddsItAgain(t *testing.T) {
	t.Parallel()
	drops := map[string]DropAsked{
		"operator": {By: "naresh", Reason: "not wanted", Asked: 7},
		"decision": {By: "naresh", Decision: 9},
		"closed":   {Status: "WONT DO"},
	}
	adds := map[string]struct {
		before, after []string // who added it before and after the drop
		out           bool
	}{
		"filed by a request":          {before: []string{requestAdder + "17"}, out: true},
		"a request, then afm":         {before: []string{requestAdder + "17"}, after: []string{"afm", requestAdder + "18"}, out: true},
		"added by hand before":        {before: []string{"naresh"}, out: true},
		"under the epic":              {out: true},
		"added by a person after":     {before: []string{requestAdder + "17"}, after: []string{"naresh"}, out: false},
		"added by a person, then afm": {after: []string{"naresh", "afm"}, out: false},
	}
	for dropName, body := range drops {
		for addName, tc := range adds {
			t.Run(dropName+"/"+addName, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				r := newRig(t, "DEV-1")
				s := r.scheduler(t, 1)
				l := newLoop()
				for _, by := range tc.before {
					addEvent(t, r, EventTicketAdded, by)
				}
				s.drop(ctx, l, store.Ticket{Key: "DEV-2"}, "dropped", body)
				for _, by := range tc.after {
					addEvent(t, r, EventTicketAdded, by)
				}
				if got := s.keptOut(ctx, l, "DEV-2"); got != tc.out {
					t.Errorf("kept out = %v, want %v", got, tc.out)
				}
			})
		}
	}
}

func addEvent(t *testing.T, r *rig, kind, body string) {
	t.Helper()
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: kind, Subject: "DEV-2", Body: body}); err != nil {
		t.Fatal(err)
	}
}

// Naming a dropped ticket again, as afm run --continue <run> --ticket does,
// is what brings it back.
func TestADroppedTicketAddedAgainByAPersonJoins(t *testing.T) {
	t.Parallel()
	r, j, done := fileAndDrop(t)
	addByHand(t, r, "DEV-2")
	waitFor(t, "DEV-2 to join again", func() bool { return slices.Contains(j.askedFor(), "DEV-2") })
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want it joined and built once a person added it again", got)
	}
}

// addOnDropStore has a person add each ticket again the instant it is
// saved as dropped, the soonest anyone can see the drop.
type addOnDropStore struct {
	*store.Store
}

func (s addOnDropStore) SaveTicket(ctx context.Context, t store.Ticket) error {
	if err := s.Store.SaveTicket(ctx, t); err != nil || t.State != StateDropped {
		return err
	}
	_, err := s.AppendEvent(ctx, store.Event{RunID: t.RunID, Kind: EventTicketAdded, Subject: t.Key, Body: "naresh"})
	return err
}

// A person who sees a ticket dropped and adds it again at once brings it
// back: the drop is on record before the ticket reads dropped, so their add
// never counts as made before it.
func TestAReAddAsSoonAsATicketReadsDroppedBringsItBack(t *testing.T) {
	t.Parallel()
	drops := map[string]DropAsked{
		"operator": {By: "naresh", Reason: "not wanted", Asked: 7},
		"decision": {By: "naresh", Decision: 9},
		"closed":   {Status: "WONT DO"},
	}
	for name, body := range drops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			s := r.scheduler(t, 1)
			s.d.Store = addOnDropStore{r.store}
			l := newLoop()
			s.drop(ctx, l, store.Ticket{Key: "DEV-2"}, "dropped", body)
			if s.keptOut(ctx, l, "DEV-2") {
				t.Error("kept out after a person added it again, want it back")
			}
		})
	}
}
