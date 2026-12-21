package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/commandtracker"
)

// XY-4773's builder asked to move this criterion to XY-4767.
const (
	gapS1 = "requirements-gap@v1.2#7.s1"
	gapS8 = "requirements-gap@v1.2#7.s8"
	gapS9 = "requirements-gap@v1.2#7.s9"

	refusedAndHidden = "Naresh, a Super Admin who is not a founder, is refused (403) an edit and a two-step reset of Amit, and is offered neither (allowed_actions)."
	refusedHalf      = "Naresh, a Super Admin who is not a founder, is refused (403) an edit and a two-step reset of Amit."
	hiddenHalf       = "Naresh, a Super Admin who is not a founder, is offered neither an edit nor a two-step reset of Amit (allowed_actions)."

	xy4773Desc = "Super Admin edits.\n\n## Acceptance criteria\n\n* A founder edits Amit\n* " + refusedAndHidden +
		"\n\n## Requirements\n\n* " + gapS8 + "\n* " + gapS9 + "\n"
	xy4767Desc = "Allowed actions.\n\n## Acceptance criteria\n\n* Each user row lists its allowed_actions\n\n## Requirements\n\n* " + gapS1 + "\n"

	narrowingNote = "Move only the \"offered neither (allowed_actions)\" half and clause " + gapS9 + " to XY-4767; XY-4773 keeps the 403 half."
)

// fakeNotes is the agent that reads a person's note into the edits a
// ticket request makes.
type fakeNotes struct {
	mu    sync.Mutex
	got   []plan.RequestNote
	edits plan.RequestEdits
	err   error
}

func (f *fakeNotes) ApplyRequestNote(_ context.Context, n plan.RequestNote) (plan.RequestEdits, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, n)
	return f.edits, f.err
}

// An agent that cannot run, at the usage cap, leaves the answer standing
// for the next poll rather than putting it back to the person.
func TestANoteUnreadAtTheUsageCapWaitsForTheNextPoll(t *testing.T) {
	t.Parallel()
	rg, s, read := xy4773(t, &fakeNotes{err: runtime.ErrUsageCap})
	d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move",
		Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}}, narrowingNote)
	if d.State != store.PersonDecisionAnswered || !d.AppliedAt.IsZero() || d.ApplyError != "" {
		t.Errorf("decision = state %q, applied %v, error %q; want it answered and waiting", d.State, d.AppliedAt, d.ApplyError)
	}
	if read("XY-4773").Description != xy4773Desc {
		t.Error("XY-4773 was edited")
	}
}

// failOnce is a ledger whose first RemoveCarrier fails.
type failOnce struct {
	Ledger
	mu     sync.Mutex
	failed bool
}

func (f *failOnce) RemoveCarrier(ctx context.Context, clause, ticket string) error {
	f.mu.Lock()
	first := !f.failed
	f.failed = true
	f.mu.Unlock()
	if first {
		return errors.New("database is locked")
	}
	return f.Ledger.RemoveCarrier(ctx, clause, ticket)
}

// A clause step that fails on the source reopens the decision without the
// move counted as done, so answering again finishes it: the source loses
// the clause in its Requirements and in the ledger, and is told.
func TestASourceClauseStepThatFailsIsFinishedByTheRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rg, s, read := xy4773(t, nil)
	s.d.Ledger = &failOnce{Ledger: rg.store}
	r := decision.Request{Ticket: "XY-4773", Summary: "Move", Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}}
	d := applyWithNote(t, rg, s, r, "")
	if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, "database is locked") {
		t.Fatalf("decision = state %q, error %q; want it open again", d.State, d.ApplyError)
	}
	if _, ok := rg.applySteps(t, "XY-4773")[StepMoved]; ok {
		t.Error("the move was recorded as done before the source's clauses moved")
	}
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	got, _ := rg.store.PersonDecisionByID(ctx, d.ID)
	if got.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied on the retry", got)
	}
	src := read("XY-4773")
	if ids := tracker.RequirementsItems(src.Description); !slices.Equal(ids, []string{gapS8}) {
		t.Errorf("XY-4773 requirements = %q, want only %s", ids, gapS8)
	}
	if c := carriers(t, rg, gapS9); !slices.Equal(c, []string{"XY-4767"}) {
		t.Errorf("ledger carriers of %s = %q, want XY-4767 alone", gapS9, c)
	}
	if got := tracker.CriteriaItems(src.Description); !slices.Equal(got, []string{"A founder edits Amit"}) {
		t.Errorf("XY-4773 criteria = %q, want the criterion moved off", got)
	}
	if !commentsName(src.Comments, "Requirements lost "+gapS9) {
		t.Errorf("XY-4773 comments = %q, want the move reported", src.Comments)
	}
}

// failSourceOnce is a command tracker whose first edit taking a criterion
// off the source fails.
type failSourceOnce struct {
	*commandtracker.Tracker
	mu     sync.Mutex
	failed bool
}

func (f *failSourceOnce) EditCriteria(ctx context.Context, key string, e tracker.CriteriaEdit) error {
	f.mu.Lock()
	first := !f.failed && len(e.Remove) > 0
	f.failed = f.failed || first
	f.mu.Unlock()
	if first {
		return errors.New("jira timed out")
	}
	return f.Tracker.EditCriteria(ctx, key, e)
}

// A source whose criterion edit fails after its clauses moved is finished
// by answering again: the clauses it gave up in the first try are not held
// against the request, with the ledger and without it.
func TestASourceCriterionEditThatFailsIsFinishedByTheRetry(t *testing.T) {
	t.Parallel()
	for _, ledger := range []bool{true, false} {
		t.Run(fmt.Sprintf("ledger %t", ledger), func(t *testing.T) {
			t.Parallel()
			retryAfterSourceFails(t, ledger)
		})
	}
}

func retryAfterSourceFails(t *testing.T, ledger bool) {
	t.Helper()
	ctx := context.Background()
	rg, s, read := xy4773(t, nil)
	s.d.Tracker = &failSourceOnce{Tracker: s.d.Tracker.(*commandtracker.Tracker)}
	if !ledger {
		s.d.Ledger = nil
	}
	r := decision.Request{Ticket: "XY-4773", Summary: "Move", Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}}
	d := applyWithNote(t, rg, s, r, "")
	if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, "jira timed out") {
		t.Fatalf("decision = state %q, error %q; want it open again", d.State, d.ApplyError)
	}
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	got, _ := rg.store.PersonDecisionByID(ctx, d.ID)
	if got.AppliedAt.IsZero() {
		t.Fatalf("decision = state %q, error %q; want it applied on the retry", got.State, got.ApplyError)
	}
	src := read("XY-4773")
	if c := tracker.CriteriaItems(src.Description); !slices.Equal(c, []string{"A founder edits Amit"}) {
		t.Errorf("XY-4773 criteria = %q, want the criterion moved off", c)
	}
	if ids := tracker.RequirementsItems(src.Description); !slices.Equal(ids, []string{gapS8}) {
		t.Errorf("XY-4773 requirements = %q, want only %s", ids, gapS8)
	}
}

// xy4773 is XY-4773 and XY-4767 in a command tracker, the clauses they
// carry in afm's ledger, and a scheduler over both.
func xy4773(t *testing.T, notes RequestNotes) (*rig, *Scheduler, func(string) fakeCmdTicket) {
	t.Helper()
	ctx := context.Background()
	ct, read := cmdTracker(t,
		fakeCmdTicket{Key: "XY-4773", Title: "Super Admin edits", Description: xy4773Desc, Status: "Todo"},
		fakeCmdTicket{Key: "XY-4767", Title: "Allowed actions", Description: xy4767Desc, Status: "Todo"})
	rg := newRig(t)
	if _, err := rg.store.CreateIntake(ctx, store.IntakeDoc{Name: "requirements-gap", Version: "1.2", Epic: "XY-4576", Format: "markdown"}, []store.IntakeClause{
		{ID: gapS1, Requirement: "7", Sentence: 1, Text: "Rows list allowed actions."},
		{ID: gapS8, Requirement: "7", Sentence: 8, Text: "Founders edit anyone."},
		{ID: gapS9, Requirement: "7", Sentence: 9, Text: "Others are neither allowed nor offered it."},
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.LedgerEntry{{Clause: gapS1, Ticket: "XY-4767"}, {Clause: gapS8, Ticket: "XY-4773"}, {Clause: gapS9, Ticket: "XY-4773"}} {
		e.State = store.LedgerCarried
		if err := rg.store.SetLedger(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	s := rg.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions, s.d.Ledger = ct, rg.store, rg.store
	if notes != nil {
		s.d.RequestNotes = notes
	}
	return rg, s, read
}

// applyWithNote files r, answers it "apply" with note, and applies it.
func applyWithNote(t *testing.T, rg *rig, s *Scheduler, r decision.Request, note string) store.PersonDecision {
	t.Helper()
	ctx := context.Background()
	d, err := decision.FileRequest(ctx, rg.store, rg.runID, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, rg.store, d.ID, "1", note, "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	got, err := rg.store.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// carriers are the tickets afm's ledger names as carrying clause.
func carriers(t *testing.T, rg *rig, clause string) []string {
	t.Helper()
	docs, err := rg.store.ListIntakes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range docs {
		es, err := rg.store.IntakeLedger(context.Background(), d.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if e.Clause == clause && e.State == store.LedgerCarried {
				out = append(out, e.Ticket)
			}
		}
	}
	return out
}

func commentsName(cs []string, words ...string) bool {
	return slices.ContainsFunc(cs, func(c string) bool {
		for _, w := range words {
			if !strings.Contains(c, w) {
				return false
			}
		}
		return true
	})
}

// A move with no note moves the criterion and the clauses the request says
// it carries: the target's Requirements gain them, the source's lose them,
// the ledger names the target and drops the source, and the comments say
// which clauses moved.
func TestAMoveCarriesItsClausesOnBothTicketsAndInTheLedger(t *testing.T) {
	t.Parallel()
	rg, s, read := xy4773(t, nil)
	d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move allowed_actions to XY-4767",
		Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}, ProposedBy: "builder"}, "")

	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	src, dst := read("XY-4773"), read("XY-4767")
	if got := tracker.RequirementsItems(src.Description); !slices.Equal(got, []string{gapS8}) {
		t.Errorf("XY-4773 requirements = %q, want only %s", got, gapS8)
	}
	if got := tracker.RequirementsItems(dst.Description); !slices.Equal(got, []string{gapS1, gapS9}) {
		t.Errorf("XY-4767 requirements = %q, want %s added", got, gapS9)
	}
	if got := tracker.CriteriaItems(src.Description); !slices.Equal(got, []string{"A founder edits Amit"}) {
		t.Errorf("XY-4773 criteria = %q, want the criterion moved off", got)
	}
	if got := carriers(t, rg, gapS9); !slices.Equal(got, []string{"XY-4767"}) {
		t.Errorf("ledger carriers of %s = %q, want XY-4767 alone", gapS9, got)
	}
	if got := carriers(t, rg, gapS8); !slices.Equal(got, []string{"XY-4773"}) {
		t.Errorf("ledger carriers of %s = %q, want XY-4773 still", gapS8, got)
	}
	if !commentsName(dst.Comments, "Requirements gained "+gapS9, "XY-4773") || !commentsName(src.Comments, "Requirements lost "+gapS9, "XY-4767") {
		t.Errorf("comments XY-4767 %q, XY-4773 %q; want both naming the clause that moved", dst.Comments, src.Comments)
	}
	if step := rg.applySteps(t, "XY-4767")[StepRequirements]; !strings.Contains(step.Detail, gapS9) {
		t.Errorf("XY-4767's requirements step = %+v, want %s recorded", step, gapS9)
	}
}

// A request naming a clause its ticket does not carry is not applied: the
// decision goes back to its person saying so, and nothing is edited.
func TestAMoveNamingAClauseTheSourceLacksIsPutBack(t *testing.T) {
	t.Parallel()
	rg, s, read := xy4773(t, nil)
	d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move",
		Criterion: refusedAndHidden, Clauses: []string{gapS1}, MoveTo: []string{"XY-4767"}, ProposedBy: "builder"}, "")

	if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, gapS1) {
		t.Errorf("decision = state %q, error %q; want it open again naming %s", d.State, d.ApplyError, gapS1)
	}
	if got := read("XY-4773").Description; got != xy4773Desc {
		t.Errorf("XY-4773 = %q, want it untouched", got)
	}
}

// The operator's answer to the move request: a note that narrows the move splits
// the criterion as it says. XY-4767 gains the allowed_actions half and
// 7.s9, XY-4773 keeps the 403 half and loses 7.s9, the ledger follows, and
// the decision's timeline shows each edit.
func TestANarrowingNoteSplitsTheCriterionAsItSays(t *testing.T) {
	t.Parallel()
	notes := &fakeNotes{edits: plan.RequestEdits{Reason: "the note moves the allowed_actions half only", Edits: []plan.TicketEdit{
		{Ticket: "XY-4767", Add: []string{hiddenHalf}, AddClauses: []string{gapS9}},
		{Ticket: "XY-4773", Remove: []string{refusedAndHidden}, Add: []string{refusedHalf}, RemoveClauses: []string{gapS9}},
	}}}
	rg, s, read := xy4773(t, notes)
	d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move allowed_actions to XY-4767",
		Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}, ProposedBy: "builder"}, narrowingNote)

	if d.AppliedAt.IsZero() {
		t.Fatalf("decision = %+v, want it applied", d)
	}
	if len(notes.got) != 1 || notes.got[0].Decision.Note != narrowingNote || notes.got[0].Criterion != refusedAndHidden ||
		len(notes.got[0].Tickets) != 2 || !slices.Contains(notes.got[0].Carried, gapS9) {
		t.Fatalf("the agent was shown %+v; want the note, the request, both tickets and the clauses XY-4773 carries", notes.got)
	}
	src, dst := read("XY-4773"), read("XY-4767")
	if got := tracker.CriteriaItems(src.Description); !slices.Equal(got, []string{"A founder edits Amit", refusedHalf}) {
		t.Errorf("XY-4773 criteria = %q, want it to keep the 403 half", got)
	}
	if got := tracker.CriteriaItems(dst.Description); !slices.Equal(got, []string{"Each user row lists its allowed_actions", hiddenHalf}) {
		t.Errorf("XY-4767 criteria = %q, want the allowed_actions half alone added", got)
	}
	if got := tracker.RequirementsItems(src.Description); !slices.Equal(got, []string{gapS8}) {
		t.Errorf("XY-4773 requirements = %q, want %s gone", got, gapS9)
	}
	if got := tracker.RequirementsItems(dst.Description); !slices.Equal(got, []string{gapS1, gapS9}) {
		t.Errorf("XY-4767 requirements = %q, want %s added", got, gapS9)
	}
	if got := carriers(t, rg, gapS9); !slices.Equal(got, []string{"XY-4767"}) {
		t.Errorf("ledger carriers of %s = %q, want XY-4767 alone", gapS9, got)
	}
	if step := rg.applySteps(t, "XY-4773")[StepMoved]; !strings.Contains(step.Detail, refusedHalf) {
		t.Errorf("XY-4773's step = %+v, want the half it keeps recorded", step)
	}
	if step := rg.applySteps(t, "XY-4767")[StepCriteria]; !strings.Contains(step.Detail, hiddenHalf) {
		t.Errorf("XY-4767's step = %+v, want the half it gains recorded", step)
	}
	if !commentsName(src.Comments, "Requirements lost "+gapS9) || !commentsName(dst.Comments, "Requirements gained "+gapS9) {
		t.Errorf("comments XY-4773 %q, XY-4767 %q; want both naming %s", src.Comments, dst.Comments, gapS9)
	}
}

// A note the agent cannot apply leaves both tickets as they are and puts
// the decision back to its person with why.
func TestANoteThatCannotBeAppliedPutsTheDecisionBack(t *testing.T) {
	t.Parallel()
	why := "the note names clause 7.s12, which XY-4773 does not carry"
	notes := &fakeNotes{edits: plan.RequestEdits{Cannot: why}}
	rg, s, read := xy4773(t, notes)
	d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move",
		Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}, ProposedBy: "builder"}, "move 7.s12 too")

	if d.State != store.PersonDecisionOpen || !d.AppliedAt.IsZero() || !strings.Contains(d.ApplyError, why) {
		t.Errorf("decision = state %q, applied %v, error %q; want it open again saying why", d.State, d.AppliedAt, d.ApplyError)
	}
	if read("XY-4773").Description != xy4773Desc || read("XY-4767").Description != xy4767Desc {
		t.Error("a ticket was edited for a note that could not be applied")
	}
	if got := carriers(t, rg, gapS9); !slices.Equal(got, []string{"XY-4773"}) {
		t.Errorf("ledger carriers of %s = %q, want XY-4773 still", gapS9, got)
	}
}

// Edits that reach past the request are refused as the agent's: a person
// gets the decision back rather than a ticket edited beyond what they chose.
func TestNoteEditsBeyondTheRequestAreRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edits []plan.TicketEdit
		want  string
	}{
		{name: "another ticket", edits: []plan.TicketEdit{{Ticket: "XY-9", Add: []string{"x"}}}, want: "XY-9"},
		{name: "a clause the source lacks", edits: []plan.TicketEdit{{Ticket: "XY-4767", AddClauses: []string{gapS1}}}, want: gapS1},
		{name: "a target losing a criterion", edits: []plan.TicketEdit{{Ticket: "XY-4767", Remove: []string{"Each user row lists its allowed_actions"}}}, want: "XY-4767"},
		{name: "no edits", edits: nil, want: "no edits"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rg, s, read := xy4773(t, &fakeNotes{edits: plan.RequestEdits{Reason: "r", Edits: tt.edits}})
			d := applyWithNote(t, rg, s, decision.Request{Ticket: "XY-4773", Summary: "Move",
				Criterion: refusedAndHidden, Clauses: []string{gapS9}, MoveTo: []string{"XY-4767"}}, "a note")
			if d.State != store.PersonDecisionOpen || !strings.Contains(d.ApplyError, tt.want) {
				t.Errorf("decision = state %q, error %q; want it open again naming %q", d.State, d.ApplyError, tt.want)
			}
			if read("XY-4767").Description != xy4767Desc {
				t.Error("XY-4767 was edited")
			}
		})
	}
}
