package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/commandtracker"
)

const (
	linkedCriterion = "The [export guide](https://example.com/export) lists every `acme_export` field"
	// quotedPlain is linkedCriterion as a builder quotes it from the page.
	quotedPlain = "The export guide lists every acme_export field"
	linkedDesc  = "Exports.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n* " + linkedCriterion + "\n"
)

func TestARequestMovesACriterionWithLinks(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: linkedDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	_, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move the export",
		Criterion: quotedPlain, MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	if got := tracker.CriteriaItems(read("XY-4076").Description); !slices.Equal(got, []string{"A chargeback is recorded"}) {
		t.Errorf("XY-4076 criteria = %q, want the export criterion moved off", got)
	}
	if got := tracker.CriteriaItems(read("XY-4077").Description); !slices.Equal(got, []string{"Search finds statements", linkedCriterion}) {
		t.Errorf("XY-4077 criteria = %q, want the criterion as the source had it", got)
	}
}

func TestASplitFilesTheCriterionWithItsLinks(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t, fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: linkedDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Export", Criterion: quotedPlain, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	filed := rg.applySteps(t, "XY-4076")[StepFiled].Filed
	if got := tracker.CriteriaItems(read(filed).Description); !slices.Equal(got, []string{linkedCriterion}) {
		t.Errorf("%s criteria = %q, want the criterion as the source had it", filed, got)
	}
}

// failedSteps counts the timeline steps saying decision id's changes failed.
func failedSteps(t *testing.T, r *rig, id int64) int {
	t.Helper()
	evs, err := r.store.DecisionEvents(context.Background(), EventDecisionApplied, id)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if strings.Contains(e.Body, `"step":"`+StepCriteriaFailed+`"`) {
			n++
		}
	}
	return n
}

// A request that cannot be applied is reported once, saying what to do by
// hand, however often it is answered the same way.
func TestAnUnappliableRequestIsReportedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: srcDesc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
	rg, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move", Criterion: "Not on the ticket",
		MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = ct, rg.store
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	if n := failedSteps(t, rg, d.ID); n != 1 {
		t.Errorf("failed steps = %d, want the failure reported once", n)
	}
	if cs := read("XY-4076").Comments; len(cs) != 0 {
		t.Errorf("comments = %q, want none: the report is in the inbox", cs)
	}
	why := applyErrorOf(t, rg, d.ID)
	for _, want := range []string{"by hand", "Not on the ticket", "XY-4077"} {
		if !strings.Contains(why, want) {
			t.Errorf("apply error = %q, want it to say %q", why, want)
		}
	}
}

// A request a person already made by hand is applied, not refused.
func TestARequestMadeByHandIsApplied(t *testing.T) {
	t.Parallel()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: "C.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n", Status: "Todo"},
		fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: linkedDesc, Status: "Todo"})
	_, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move", Criterion: quotedPlain,
		MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})
	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	if got := tracker.CriteriaItems(read("XY-4077").Description); len(got) != 2 {
		t.Errorf("XY-4077 criteria = %q, want them left as made by hand", got)
	}
}

const (
	specA = "See [the spec](https://example.com/a)"
	specB = "See [the spec](https://example.com/b)"
)

// A target that already has a matching criterion does not make a move done
// by hand while the source may still have it: it is reported, not dropped.
func TestARequestTheSourceStillHasIsNotTakenAsMadeByHand(t *testing.T) {
	t.Parallel()
	// Each leaves "See the spec" finding no one criterion of the source's.
	for name, items := range map[string]string{
		"the quote fits two":        "* " + specA + "\n* " + specB + "\n",
		"it differs by punctuation": "* See the spec.\n",
		"it differs by letter case": "* see the spec\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := "Specs.\n\n## Acceptance criteria\n\n* A chargeback is recorded\n" + items
			ct, read := cmdTracker(t,
				fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: src, Status: "Todo"},
				fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc + "* " + specA + "\n", Status: "Todo"})
			_, d := applyRequestOn(t, ct, decision.Request{Ticket: "XY-4076", Summary: "Move", Criterion: "See the spec",
				MoveTo: []string{"XY-4077"}, ProposedBy: "qa"})
			if !d.AppliedAt.IsZero() || !strings.Contains(d.ApplyError, "by hand") {
				t.Errorf("decision = %+v, want it open saying what to do by hand", d)
			}
			if got := read("XY-4076").Description; got != src {
				t.Errorf("XY-4076 = %q, want it left alone", got)
			}
		})
	}
}

// writesRefused is a command tracker that reads tickets and refuses every
// write to their criteria and Requirements.
type writesRefused struct{ *commandtracker.Tracker }

var errForbidden = errors.New("403 forbidden")

func (writesRefused) EditCriteria(context.Context, string, tracker.CriteriaEdit) error {
	return errForbidden
}

func (writesRefused) EditRequirements(context.Context, string, tracker.RequirementsEdit) error {
	return errForbidden
}

// Where afm cannot write, following the report of a failed move by hand and
// answering again applies the request.
func TestARequestMadeByHandWhereAfmCannotWrite(t *testing.T) {
	t.Parallel()
	const clause = "REQ-1.1"
	for name, c := range map[string]struct {
		clauses []string
		cannot  func(open func(string) *commandtracker.Tracker) tracker.Tracker
	}{
		"a program without set_criteria": {cannot: func(open func(string) *commandtracker.Tracker) tracker.Tracker {
			return open("nocriteria")
		}},
		"every write refused": {clauses: []string{clause}, cannot: func(open func(string) *commandtracker.Tracker) tracker.Tracker {
			return writesRefused{open("")}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := linkedDesc
			for _, id := range c.clauses {
				src += "\n## Requirements\n\n* " + id + "\n"
			}
			open, read := cmdTrackerModes(t,
				fakeCmdTicket{Key: "XY-4076", Title: "Chargebacks", Description: src, Status: "Todo"},
				fakeCmdTicket{Key: "XY-4077", Title: "Search", Description: dstDesc, Status: "Todo"})
			apply := moveRequestOn(t, c.cannot(open), c.clauses)
			if got := apply(); !got.AppliedAt.IsZero() || !strings.Contains(got.ApplyError, "by hand") {
				t.Fatalf("decision = %+v, want it open saying what to do by hand", got)
			}
			moveByHand(t, open(""), c.clauses)
			if got := apply(); got.AppliedAt.IsZero() {
				t.Fatalf("decision = %+v, want it applied", got)
			}
			if got := tracker.CriteriaItems(read("XY-4077").Description); len(got) != 2 {
				t.Errorf("XY-4077 criteria = %q, want them as made by hand", got)
			}
		})
	}
}

// moveRequestOn files a request on tr to move the linked criterion, with
// clauses, and returns a func that answers it "apply", applies it and reads
// the decision back.
func moveRequestOn(t *testing.T, tr tracker.Tracker, clauses []string) func() store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	rg := newRig(t)
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = tr, rg.store
	d, err := decision.FileRequest(ctx, rg.store, rg.runID, decision.Request{Ticket: "XY-4076", Summary: "Move",
		Criterion: quotedPlain, MoveTo: []string{"XY-4077"}, Clauses: clauses, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	return func() store.PersonDecision {
		t.Helper()
		if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
			t.Fatal(err)
		}
		s.applyRequests(ctx, newLoop())
		got, err := rg.store.PersonDecisionByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
}

// moveByHand makes, as a person, the move of the linked criterion and its
// clauses from XY-4076 to XY-4077.
func moveByHand(t *testing.T, person *commandtracker.Tracker, clauses []string) {
	t.Helper()
	ctx := context.Background()
	err := errors.Join(
		person.EditCriteria(ctx, "XY-4077", tracker.CriteriaEdit{Add: []string{linkedCriterion}}),
		person.EditCriteria(ctx, "XY-4076", tracker.CriteriaEdit{Remove: []string{linkedCriterion}}))
	if len(clauses) > 0 {
		err = errors.Join(err,
			person.EditRequirements(ctx, "XY-4077", tracker.RequirementsEdit{Add: clauses}),
			person.EditRequirements(ctx, "XY-4076", tracker.RequirementsEdit{Remove: clauses}))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// An answer read from the question ticket that could not be applied is not
// read again: only a new comment answers it again.
func TestAFailedTrackerAnswerIsNotReadAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, _, start := requestRig(t, "In Review")
	d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: "Move",
		Criterion: "Not on the ticket", MoveTo: []string{"DEV-1"}, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := ft.FileQuestion(ctx, tracker.Question{Team: "DEV", Project: "AgenticForeman 0.1", Summary: "Q: move it?",
		Context: "asked", Options: d.Options, Source: "afm run", Blocks: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetPersonDecisionTicket(ctx, d.ID, q.Key, q.URL, decision.BecauseAsked); err != nil {
		t.Fatal(err)
	}
	if err := ft.Comment(ctx, q.Key, "Answer: 1"); err != nil {
		t.Fatal(err)
	}
	s := start()
	l := newLoop()
	poll := func() store.PersonDecision {
		t.Helper()
		s.syncDecisions(ctx)
		s.applyRequests(ctx, l)
		got, err := r.store.PersonDecisionByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for range 3 {
		if got := poll(); got.State != store.PersonDecisionOpen || got.TrackerAnswer != "" {
			t.Fatalf("decision = %+v, want it open", got)
		}
	}
	if n := failedSteps(t, r, d.ID); n != 1 {
		t.Fatalf("failed steps = %d, want one report", n)
	}
	if err := ft.Comment(ctx, q.Key, "Answer: 2"); err != nil {
		t.Fatal(err)
	}
	if got := poll(); got.State != store.PersonDecisionAnswered || got.Answer != 2 {
		t.Errorf("decision = %+v, want the new comment read", got)
	}
}

// A filing that keeps failing is given up and reported, not tried at every
// poll for ever.
func TestAFilingThatKeepsFailingIsReportedAndStops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, ft, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	s := start()
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	fc := &failingCreate{Tracker: ft}
	s.d.Tracker = fc
	l := newLoop()
	for range maxFilingTries + 2 {
		fc.fail = true
		s.applyRequests(ctx, l)
	}
	got, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.PersonDecisionOpen || !strings.Contains(got.ApplyError, "tracker is down") {
		t.Fatalf("decision = %+v, want it open saying why", got)
	}
	if n := failedSteps(t, r, d.ID); n != 1 || !strings.Contains(got.ApplyError, "by hand") {
		t.Errorf("failed steps = %d, apply error = %q; want one report saying what to do by hand", n, got.ApplyError)
	}
}

// A request that could not be applied stays with its person: the architect
// does not judge it, and so does not answer it, again.
func TestAFailedRequestIsNotJudgedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	s.d.Architect = &judgingArchitect{fakeArchitect: &fakeArchitect{st: r.store, run: r.runID}}
	d := fileExportRequest(t, r)
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", ArchitectBy, decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := r.store.ReopenPersonDecision(ctx, d.ID, "the tracker refused it"); err != nil {
		t.Fatal(err)
	}
	if req, ok, err := s.nextJudgement(ctx, newLoop()); err != nil || ok {
		t.Errorf("nextJudgement = %q, %v, %v; want none", req.what, ok, err)
	}
}

// An option's tracker changes that fail are reported in the inbox, saying
// what to do by hand, and not on the ticket.
func TestAFailingDecisionActionIsReportedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, at, d := heldOnSearchSpeed(t)
	at.failEdits = context.DeadlineExceeded
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}})
	s.d.Tracker, s.d.Decisions = at, r.store
	for range 2 {
		answer(t, r, d.ID)
		if _, _, err := s.nextApply(ctx, newLoop()); err != nil {
			t.Fatal(err)
		}
	}
	if why := applyErrorOf(t, r, d.ID); !strings.Contains(why, "by hand") {
		t.Errorf("apply error = %q, want it to say what to do by hand", why)
	}
	r.tracker.mu.Lock()
	defer r.tracker.mu.Unlock()
	if cs := r.tracker.comments["XY-4082"]; len(cs) != 0 {
		t.Errorf("comments = %q, want none", cs)
	}
}
