package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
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

// failedComments are the comments saying a tracker change failed.
func failedComments(comments []string) []string {
	return slices.DeleteFunc(slices.Clone(comments), func(c string) bool { return !strings.Contains(c, "could not apply") })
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
	got := failedComments(read("XY-4076").Comments)
	if len(got) != 1 {
		t.Fatalf("comments = %q, want the failure reported once", got)
	}
	for _, want := range []string{"by hand", "Not on the ticket", "XY-4077"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("comment = %q, want it to say %q", got[0], want)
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
	if got := failedComments(commentBodies(t, ft, "DEV-1")); len(got) != 1 {
		t.Fatalf("comments = %q, want one report", got)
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
	cs := failedComments(commentBodies(t, ft, "DEV-1"))
	if len(cs) != 1 || !strings.Contains(cs[0], "by hand") {
		t.Errorf("comments = %q, want one report saying what to do by hand", cs)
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

// An option's tracker changes that fail are reported on the ticket once,
// saying what to do by hand.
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
	r.tracker.mu.Lock()
	defer r.tracker.mu.Unlock()
	got := failedComments(r.tracker.comments["XY-4082"])
	if len(got) != 1 || !strings.Contains(got[0], "by hand") {
		t.Errorf("comments = %q, want one report saying what to do by hand", got)
	}
}
