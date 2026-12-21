package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// Two tickets, added by hand,
// never joined and nothing said why. A hand-added ticket that cannot join
// is listed with the reason, so afm status shows it.
func TestAHandAddedTicketThatCannotJoinSaysWhy(t *testing.T) {
	t.Parallel()
	notReady := `it is in "Backlog", not "Todo"`
	for name, tc := range map[string]struct {
		setup func(f *fakeTracker)
		why   string
	}{
		"unknown key": {func(*fakeTracker) {}, `the tracker does not list it in "Todo"`},
		"no criteria": {func(f *fakeTracker) {
			f.held = []tracker.Held{{Ticket: tracker.Ticket{Key: "OPS-7"}, Reason: tracker.ReasonNoCriteria}}
		}, tracker.ReasonNoCriteria},
		"not ready": {func(f *fakeTracker) {
			f.leftOut = []tracker.Held{{Ticket: tracker.Ticket{Key: "OPS-7"}, Reason: notReady}}
		}, notReady},
		"a question": {func(f *fakeTracker) {
			f.add(tracker.Ticket{Key: "OPS-7", Title: "Q: which bank?", Description: criteria})
		}, "it is a question for a person, not a ticket to build"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, j, s := joinRig(t, "")
			tc.setup(r.tracker)
			addByHand(t, r, "OPS-7")
			done := runAsync(context.Background(), s)
			started(t, r)
			waitForTicket(t, r, "OPS-7", StateQueued, NotJoiningWaits("naresh", tc.why))
			close(r.builder.release)
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := r.ticket(t, "OPS-7"); got.State != StateHeld || got.Waits != NotJoiningWaits("naresh", tc.why) {
				t.Errorf("OPS-7 = %q waiting %q at the run's end, want held with why", got.State, got.Waits)
			}
			if len(j.askedFor()) != 0 {
				t.Errorf("asked to join %v, want none", j.askedFor())
			}
		})
	}
}

// filingTracker is the fake tracker filing tickets in the ready state, as
// a ticket request's ticket is filed, and recording links.
type filingTracker struct {
	*fakeTracker
	links []string // "XY-1 blocks XY-2"
}

func (f *filingTracker) Create(_ context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	f.mu.Lock()
	key := fmt.Sprintf("DEV-%d", 1+len(f.ready))
	f.mu.Unlock()
	t := tracker.Ticket{ID: "id-" + key, Key: key, Title: nt.Title, Description: nt.Description}
	f.add(t)
	return t, nil
}

// ListReady holds a ticket with no findable criteria, as Linear does,
// rather than list it as ready.
func (f *filingTracker) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	set, err := f.fakeTracker.ListReady(ctx, q)
	ready := set.Ready[:0:0]
	for _, t := range set.Ready {
		if tracker.HasCriteria(t.Description) {
			ready = append(ready, t)
			continue
		}
		set.Held = append(set.Held, tracker.Held{Ticket: t, Reason: tracker.ReasonNoCriteria})
	}
	set.Ready = ready
	return set, err
}

func (f *filingTracker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links = append(f.links, fmt.Sprintf("%s %s %s", from, kind, to))
	return nil
}

// afm filed a ticket from an applied
// ticket request, and it did not join, even once added by hand. A ticket
// filed from an applied request joins the run as one added by hand does,
// and adding it by hand as well changes nothing.
func TestATicketFiledByAnAppliedRequestJoinsTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, j, s := joinRig(t, "")
	ft := &filingTracker{fakeTracker: r.tracker}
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
	// afm records DEV-2 as added only after filing and linking it, so the
	// person adds it by hand once afm's own record is there: otherwise the
	// hand's record came first at random and named the join.
	waitFor(t, "afm to add DEV-2", func() bool { return addedBy(t, r, "DEV-2") != "" })
	addByHand(t, r, "DEV-2")
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	want := fmt.Sprintf("joined the run: filed by afm from ticket request decision %d", d.ID)
	if got := joinedEvents(t, r)["DEV-2"]; got != want {
		t.Errorf("joined event = %q, want %q", got, want)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, asked to join %v; want it joined and built", got, j.askedFor())
	}
}

// afm filed a ticket from an
// applied request with a description and no Acceptance criteria section, so
// its own join refused it. The criteria the request states are filed as the
// ticket's Acceptance criteria, and it joins with no person editing it.
func TestATicketFiledWithItsRequestsCriteriaJoinsTheRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, s := joinRig(t, "")
	ft := &filingTracker{fakeTracker: r.tracker}
	s.d.Tracker, s.d.Decisions = ft, r.store
	want := []string{"A statement exports as CSV", "The export names its period"}
	d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: exportSummary,
		Description: "Statements need an export.", Criteria: want, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	done := runAsync(ctx, s)
	started(t, r)
	waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want it joined and built", got)
	}
	got, err := ft.Get(ctx, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	if items := tracker.CriteriaItems(got.Description); !slices.Equal(items, want) {
		t.Errorf("DEV-2 criteria = %q, want %q", items, want)
	}
	// The filed ticket names its source plainly; the decision
	// stays on the requesting ticket's comment.
	if !strings.Contains(got.Description, "Follow-up of DEV-1, raised by QA.") || strings.Contains(got.Description, "decision") {
		t.Errorf("DEV-2 description = %q, want the plain source line and no decision wording", got.Description)
	}
	named := fmt.Sprintf("ticket request (decision %d, Naresh chose: ", d.ID)
	if cs := r.tracker.commentsOn("DEV-1"); !slices.ContainsFunc(cs, func(c string) bool { return strings.Contains(c, named) }) {
		t.Errorf("comments on DEV-1 = %q, want one naming %q", cs, named)
	}
}

// afm filed a consumer without the "is blocked
// by" link its request described. A request names the tickets that
// block its new one, by key or by an earlier request's decision, and the
// pair is linked whichever of the two is applied first.
func TestARequestedConsumerIsBlockedByItsRequestedProducer(t *testing.T) {
	t.Parallel()
	for name, producerFirst := range map[string]bool{"producer first": true, "consumer first": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			producer, consumer, links := applyPair(t, producerFirst)
			for _, want := range []string{producer + " blocks " + consumer, "OPS-1 blocks " + consumer} {
				if strings.Count(links, want) != 1 {
					t.Errorf("links = %s, want %q once", links, want)
				}
			}
		})
	}
}

// applyPair files a producer's request and a consumer's blocked by it and
// by OPS-1, applies them in the order given, and returns the tickets filed
// and the links made.
func applyPair(t *testing.T, producerFirst bool) (producer, consumer, links string) {
	t.Helper()
	ctx := context.Background()
	r, _, s := joinRig(t, "")
	ft := &filingTracker{fakeTracker: r.tracker}
	s.d.Tracker, s.d.Decisions = ft, r.store
	p, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: "Producer", ProposedBy: "qa",
		Criteria: []string{"It serves the feed"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: "Consumer", ProposedBy: "qa",
		Criteria: []string{"It reads the feed"}, BlockedBy: []string{strconv.FormatInt(p.ID, 10), "OPS-1"}})
	if err != nil {
		t.Fatal(err)
	}
	order := []int64{p.ID, c.ID}
	if !producerFirst {
		order = []int64{c.ID, p.ID}
	}
	for _, id := range order {
		if _, err := decision.Answer(ctx, r.store, id, "1", "", "Naresh", decision.ViaAfm); err != nil {
			t.Fatal(err)
		}
		s.applyRequests(ctx, newLoop())
	}
	producer, consumer = s.requestFiled(ctx, p.ID), s.requestFiled(ctx, c.ID)
	if producer == "" || consumer == "" {
		t.Fatalf("filed producer %q, consumer %q", producer, consumer)
	}
	return producer, consumer, strings.Join(ft.links, "; ")
}

// addedBy is who first added key to the run, "" while nobody has.
func addedBy(t *testing.T, r *rig, key string) string {
	t.Helper()
	evs, err := r.store.ListKindEvents(context.Background(), r.runID, EventTicketAdded)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Subject == key {
			return e.Body
		}
	}
	return ""
}
