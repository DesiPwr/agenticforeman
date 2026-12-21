package scheduler

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// questionTracker is the fake tracker that also files question tickets and
// reads their comments, as Linear does.
type questionTracker struct {
	*fakeTracker
	qmu      sync.Mutex
	filed    []tracker.Question
	answers  map[string][]tracker.Comment
	fileOnce chan string
}

func newQuestionTracker(f *fakeTracker) *questionTracker {
	return &questionTracker{fakeTracker: f, answers: map[string][]tracker.Comment{}, fileOnce: make(chan string, 10)}
}

func (q *questionTracker) FileQuestion(_ context.Context, qn tracker.Question) (tracker.Ticket, error) {
	q.qmu.Lock()
	defer q.qmu.Unlock()
	q.filed = append(q.filed, qn)
	key := "DEV-900"
	q.fileOnce <- key
	return tracker.Ticket{Key: key, URL: "https://l/" + key}, nil
}

func (q *questionTracker) Link(context.Context, string, string, tracker.LinkKind) error { return nil }

func (q *questionTracker) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	q.qmu.Lock()
	defer q.qmu.Unlock()
	return q.answers[key], nil
}

// questions copies the filed questions under qmu: the scheduler files them
// on its own goroutines.
func (q *questionTracker) questions() []tracker.Question {
	q.qmu.Lock()
	defer q.qmu.Unlock()
	return slices.Clone(q.filed)
}

func (q *questionTracker) answer(key, body string) {
	q.qmu.Lock()
	defer q.qmu.Unlock()
	q.answers[key] = append(q.answers[key], tracker.Comment{Author: "Naresh", Body: body})
}

// fileHold files a decision, holding DEV-138.
func fileHold(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "Add who did each step to DEV-137's frozen timeline contract?",
		Tickets: []string{"DEV-137", "DEV-138"}, Hold: []string{"DEV-138"},
		Options: []string{"Add actor fields as contract v3", "Keep v2"}, Recommended: 1, Reason: "DEV-138 needs it",
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// fileKinds files one decision of each kind in r's run: a product
// question, a builder's ticket request and an operator decision, in that
// order.
func fileKinds(t *testing.T, r *rig) []store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	product := fileHold(t, r)
	request, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: "File the export", Criteria: []string{"It exports"}})
	if err != nil {
		t.Fatal(err)
	}
	operator, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Kind: store.PersonDecisionOperator, Question: "Raise the disk limit to let DEV-1's stack start?",
		Tickets: []string{"DEV-1"}, Hold: []string{"DEV-1"}, Options: []string{"Free space", "Lower the limit"},
		Recommended: 1, Reason: "the limit guards the host"})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: "architect",
		Question: "The Billing PRD says totals are net, but DEV-1's criteria show them gross on every invoice line; which do invoices show?",
		Title:    "Do invoices show net or gross totals?", Requirement: store.Requirement{Document: "Billing PRD", Version: "1.3", Clause: "4.2"},
		OnlyProductOwner: true, Tickets: []string{"DEV-1"}, Options: []string{"Net", "Gross"}, Recommended: 1, Reason: "the PRD says net"})
	if err != nil {
		t.Fatal(err)
	}
	return []store.PersonDecision{product, request, operator, owner}
}

// Every decision goes to the operator's inbox. The run files in the tracker
// only one naming the requirement it would change that only the product
// owner can decide, and those of kinds the pack lists: by default none, so
// a product, ticket-request or operator decision stays in afm's inbox.
func TestOnlyProductOwnerDecisionsAreFiledByDefault(t *testing.T) {
	t.Parallel()
	all := []string{store.PersonDecisionProduct, store.PersonDecisionTicketRequest, store.PersonDecisionOperator}
	for name, tt := range map[string]struct {
		kinds   []string
		filed   []bool
		tickets int
	}{
		"default": {nil, []bool{false, false, false, true}, 1},
		"product": {[]string{store.PersonDecisionProduct}, []bool{true, false, false, true}, 2},
		"none":    {[]string{}, []bool{false, false, false, true}, 1},
		"all":     {all, []bool{true, true, true, true}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1", "DEV-138")
			ds := fileKinds(t, r)
			qt := newQuestionTracker(r.tracker)
			s := r.scheduler(t, 1)
			s.d.Tracker, s.d.Decisions = qt, r.store
			s.cfg.DecisionsInTracker = tt.kinds
			s.syncDecisions(ctx)
			checkFiled(t, r, ds, tt.filed)
			if n := len(qt.questions()); n != tt.tickets {
				t.Errorf("filed %d question tickets, want %d", n, tt.tickets)
			}
			owner, _ := r.store.PersonDecisionByID(ctx, ds[3].ID)
			if owner.TrackerBecause != decision.BecauseProductOwner {
				t.Errorf("the product owner's decision was filed because %q, want %q", owner.TrackerBecause, decision.BecauseProductOwner)
			}
			for _, q := range qt.questions() {
				if len(q.Summary) > 83 || !strings.HasSuffix(q.Summary, "?") {
					t.Errorf("filed title %q is %d long, want at most 83 ending ?", q.Summary, len(q.Summary))
				}
			}
		})
	}
}

// checkFiled fails t unless each of ds has a question ticket just when
// filed says so.
func checkFiled(t *testing.T, r *rig, ds []store.PersonDecision, filed []bool) {
	t.Helper()
	for i, d := range ds {
		got, err := r.store.PersonDecisionByID(context.Background(), d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if has := got.TrackerKey != ""; has != filed[i] {
			t.Errorf("%s decision %d filed = %v, want %v", got.Kind, d.ID, has, filed[i])
		}
	}
}

// A ticket held for a decision does not start while the others build, and
// when the run is stopped it is held saying which decision it waits for.
func TestTicketHeldForADecisionWaitsForIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-138")
	d := fileHold(t, r)
	s := r.scheduler(t, 2)
	s.d.Decisions = r.store
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	cancel()
	if err := finish(t, done); err == nil {
		t.Fatal("Run returned nil, want the stop")
	}
	tk := r.ticket(t, "DEV-138")
	if tk.State != StateHeld || tk.Waits != decision.Waits(d) {
		t.Fatalf("DEV-138 = %q waiting %q, want held waiting %q", tk.State, tk.Waits, decision.Waits(d))
	}
	for _, req := range r.builder.starts {
		if keyOf(req.Dir) == "DEV-138" {
			t.Fatal("DEV-138 started while its decision was open")
		}
	}
}

// The run files a decision only the product owner can decide in the
// tracker as a question, reads the answer given there, and the held ticket
// then starts.
func TestAnswerInTheTrackerFreesTheHeldTicket(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-138")
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "Add who did each step to DEV-137's frozen timeline contract?",
		Requirement: store.Requirement{Document: "Timeline PRD", Version: "1.4", Clause: "3.2"}, OnlyProductOwner: true,
		Tickets: []string{"DEV-137", "DEV-138"}, Hold: []string{"DEV-138"},
		Options: []string{"Add actor fields as contract v3", "Keep v2"}, Recommended: 1, Reason: "DEV-138 needs it",
	})
	if err != nil {
		t.Fatal(err)
	}
	qt := newQuestionTracker(r.tracker)
	r.builder.hold = true
	s := r.scheduler(t, 2)
	s.d.Tracker, s.d.Decisions = qt, r.store
	done := runAsync(context.Background(), s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want DEV-1", got)
	}
	key := <-qt.fileOnce
	waitFor(t, "the question ticket kept", func() bool {
		got, err := r.store.PersonDecisionByID(context.Background(), d.ID)
		return err == nil && got.TrackerKey == key
	})
	if filed := qt.questions(); len(filed) != 1 || filed[0].Blocks != "DEV-138" || filed[0].Team != "DEV" {
		t.Fatalf("filed = %+v", filed)
	}
	qt.answer(key, "Answer: 1")
	if got := started(t, r); got != "DEV-138" {
		t.Fatalf("next build = %s, want DEV-138 once answered", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, _ := r.store.PersonDecisionByID(context.Background(), d.ID)
	if got.State != store.PersonDecisionAnswered || got.Answer != 1 || got.AnsweredBy != "Naresh" {
		t.Errorf("decision = %+v", got)
	}
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Errorf("DEV-138 = %q, want done", tk.State)
	}
}

// A question ticket listed in the ready status is never built, so it is not
// recorded as a held ticket of the run either.
func TestQuestionTicketsAreNotHeldTickets(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.tracker.held = []tracker.Held{{Ticket: tracker.Ticket{Key: "DEV-900", Title: "Q: Add actor fields?"}, Reason: tracker.ReasonNoCriteria}}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := r.store.GetTicket(context.Background(), r.runID, "DEV-900"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("GetTicket(DEV-900) err = %v, want not found", err)
	}
}
