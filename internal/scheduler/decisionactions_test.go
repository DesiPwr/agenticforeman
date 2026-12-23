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
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const (
	searchFast   = "Search answers in under a second"
	searchCached = "Repeated searches are served from the cache"
	desc4082     = "Statement search.\n\n## Acceptance criteria\n\n* Search finds statements by payee\n* " + searchFast + "\n* " + searchCached + "\n"
	fixTitle     = "Make statement search fast"
)

// actionTracker is the criteria tracker that also files tickets, lists
// each ticket with its description as it is now, as Linear does, and can
// fail its next edits, as a tracker down in an outage does.
type actionTracker struct {
	*criteriaTracker
	amu       sync.Mutex
	created   []tracker.NewTicket
	failEdits error
	// failCreate fails every filing while set.
	failCreate error
}

func (a *actionTracker) Create(_ context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	a.amu.Lock()
	if err := a.failCreate; err != nil {
		a.amu.Unlock()
		return tracker.Ticket{}, err
	}
	a.created = append(a.created, nt)
	key := fmt.Sprintf("XY-%d", 4540+len(a.created))
	a.amu.Unlock()
	a.dmu.Lock()
	a.desc[key] = nt.Description
	a.dmu.Unlock()
	return tracker.Ticket{Key: key, Title: nt.Title, Description: nt.Description}, nil
}

func (a *actionTracker) Link(context.Context, string, string, tracker.LinkKind) error { return nil }

func (a *actionTracker) SetDescription(ctx context.Context, key, desc string) error {
	a.amu.Lock()
	err := a.failEdits
	a.amu.Unlock()
	if err != nil {
		return err
	}
	return a.criteriaTracker.SetDescription(ctx, key, desc)
}

func (a *actionTracker) ListReady(ctx context.Context, q tracker.Query) (tracker.ReadySet, error) {
	set, err := a.fakeTracker.ListReady(ctx, q)
	for i, t := range set.Ready {
		if d := a.description(t.Key); d != "" {
			set.Ready[i].Description = d
		}
	}
	return set, err
}

func (a *actionTracker) filed() []tracker.NewTicket {
	a.amu.Lock()
	defer a.amu.Unlock()
	return slices.Clone(a.created)
}

// heldOnSearchSpeed is a decision on which XY-4082 is held, and its first
// option files a fix ticket for search speed and moves criteria 2 and 3
// to it.
func heldOnSearchSpeed(t *testing.T) (*rig, *actionTracker, store.PersonDecision) {
	t.Helper()
	r := newRig(t)
	r.tracker.add(tracker.Ticket{ID: "id-XY-4082", Key: "XY-4082", Title: "Statement search", Description: desc4082})
	at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4082": desc4082})}
	d, err := decision.File(context.Background(), r.store, store.PersonDecision{
		RunID: r.runID, Asker: "architect", Question: "Split search speed off XY-4082?",
		Tickets: []string{"XY-4082"}, Hold: []string{"XY-4082"},
		Options: []string{"File a new fix ticket for search speed, move XY-4082's criteria 2 and 3 to it, and XY-4082 merges",
			"Keep them on XY-4082"},
		Recommended: 1, Reason: "QA failed them twice",
		Actions: []store.TrackerAction{{Option: 1, From: "XY-4082", Title: fixTitle, Description: "Search is slow.",
			Criteria: []string{searchFast, searchCached}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, at, d
}

// The person chooses the option, so afm files the fix
// ticket with the two criteria, takes them off XY-4082 before it resumes,
// and XY-4082's builder and QA work against what is left.
func TestAnAnsweredOptionFilesATicketAndMovesItsCriteria(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, at, d := heldOnSearchSpeed(t)
	if err := r.store.SaveSession(ctx, store.Session{ID: "sess-XY-4082", RunID: r.runID, TicketKey: "XY-4082", Role: RoleBuilder, Runtime: "claude-cli"}); err != nil {
		t.Fatal(err)
	}
	r.sandboxes.kept = true
	answer(t, r, d.ID)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "the person chose to split search speed off"}})
	s.d.Tracker, s.d.Decisions = at, r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	filed := at.filed()
	if len(filed) != 1 || filed[0].Title != fixTitle || !slices.Equal(tracker.CriteriaItems(filed[0].Description), []string{searchFast, searchCached}) {
		t.Fatalf("filed = %+v, want the fix ticket carrying both criteria", filed)
	}
	if got := tracker.CriteriaItems(at.description("XY-4082")); !slices.Equal(got, []string{"Search finds statements by payee"}) {
		t.Errorf("XY-4082 criteria = %q, want the two moved off", got)
	}
	// The builder is told its criteria as they now read, and where the
	// moved ones went.
	assertOnePrompt(t, r.resumes(), "now read:\n\n* Search finds statements by payee\n\n", "moved off your ticket to XY-4541")
	if n := len(r.gate.inputs); n == 0 || strings.Contains(r.gate.inputs[n-1].Criteria, searchFast) {
		t.Errorf("QA judged %q, want XY-4082's criteria without the moved ones", r.gate.inputs[n-1].Criteria)
	}
	if got, _ := r.store.PersonDecisionByID(ctx, d.ID); got.AppliedAt.IsZero() {
		t.Error("the decision is not marked applied")
	}
	if steps := r.applySteps(t, "XY-4082"); steps[StepFiled].Filed != "XY-4541" || steps[StepMoved].By != "Naresh" {
		t.Errorf("XY-4082 steps = %+v, want the filing and the move with who decided", steps)
	}
}

// A tracker that fails while applying the option reopens the decision with
// the error, and XY-4082 stays held. Answered again once the tracker is
// back, it is applied without filing the ticket twice.
func TestAFailingTrackerLeavesTheDecisionOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, at, d := heldOnSearchSpeed(t)
	at.failEdits = errors.New("tracker is down")
	answer(t, r, d.ID)
	s := r.brokered(t, 1, &fakeArchitect{apply: plan.Applied{Reason: "as chosen"}})
	s.d.Tracker, s.d.Decisions = at, r.store
	l := newLoop()
	if req, ok, err := s.nextApply(ctx, l); err != nil || ok {
		t.Fatalf("nextApply = %q, %v, %v; want nothing put to the architect", req.what, ok, err)
	}
	got, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.PersonDecisionOpen || !strings.Contains(got.ApplyError, "tracker is down") {
		t.Fatalf("decision = %+v, want it open with the tracker's error", got)
	}
	if open, ok := s.holdingDecisions(ctx); !ok || !slices.ContainsFunc(open, func(o store.PersonDecision) bool { return slices.Contains(o.Hold, "XY-4082") }) {
		t.Errorf("holding decisions = %+v, want XY-4082 still held", open)
	}
	if rs, _ := r.store.ListResumes(ctx, "XY-4082"); len(rs) != 0 {
		t.Errorf("resumes = %+v, want none while the decision is open", rs)
	}
	if desc := at.description("XY-4082"); desc != desc4082 {
		t.Errorf("XY-4082 = %q, want it unchanged", desc)
	}

	at.amu.Lock()
	at.failEdits = nil
	at.amu.Unlock()
	answer(t, r, d.ID)
	if _, ok, err := s.nextApply(ctx, l); err != nil || !ok {
		got, _ := r.store.PersonDecisionByID(ctx, d.ID)
		t.Fatalf("nextApply = %v, %v (decision %s: %s); want the decision put to the architect once applied in the tracker", ok, err, got.State, got.ApplyError)
	}
	if filed := at.filed(); len(filed) != 1 {
		t.Errorf("filed = %+v, want the fix ticket filed once", filed)
	}
	if got := tracker.CriteriaItems(at.description("XY-4082")); !slices.Equal(got, []string{"Search finds statements by payee"}) {
		t.Errorf("XY-4082 criteria = %q, want the two moved off", got)
	}
}

// An option that moves criteria to an existing ticket adds them there and
// takes them off the held one; one naming a criterion the ticket does not
// have, or a tracker that cannot rewrite criteria, changes nothing.
func TestAnOptionMovesCriteriaToAnExistingTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		criteria []string
		readOnly bool
		wantErr  string
	}{
		{name: "moved", criteria: []string{searchFast, searchCached}},
		{name: "not on the ticket", criteria: []string{"Search speaks French"}, wantErr: "is not one of XY-4082's criteria"},
		{name: "read-only tracker", criteria: []string{searchFast}, readOnly: true, wantErr: "cannot read and rewrite"},
	} {
		r := newRig(t)
		at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4082": desc4082, "XY-4090": desc4080})}
		d := store.PersonDecision{ID: 7, Answer: 1, AnsweredBy: "Naresh", Question: "Move search speed?", Tickets: []string{"XY-4082", "XY-4090"},
			Hold: []string{"XY-4082"}, Options: []string{"Move them", "Keep them"},
			Actions: []store.TrackerAction{{Option: 1, From: "XY-4082", To: "XY-4090", Criteria: tc.criteria}, {Option: 2, Title: "Unused", Criteria: []string{"x"}}}}
		s := r.scheduler(t, 1)
		s.d.Tracker, s.d.Decisions = at, r.store
		if tc.readOnly {
			s.d.Tracker = &getOnlyTracker{fakeTracker: r.tracker, desc: map[string]string{"XY-4082": desc4082, "XY-4090": desc4080}}
		}
		a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
		err := s.applyActions(ctx, newLoop(), a)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || at.description("XY-4082") != desc4082 {
				t.Errorf("%s: err = %v, XY-4082 = %q; want %q and nothing changed", tc.name, err, at.description("XY-4082"), tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		assertMovedTo4090(t, at, a)
	}
}

// Applying a move to an existing ticket again, as when the architect's
// turn failed after it or the run stopped before the decision was marked
// applied, finds the criteria already moved and changes nothing more.
func TestAMoveToAnExistingTicketIsAppliedAgainSafely(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	at := &actionTracker{criteriaTracker: newCriteriaTracker(r.tracker, map[string]string{"XY-4082": desc4082, "XY-4090": desc4080})}
	d := store.PersonDecision{ID: 7, Answer: 1, AnsweredBy: "Naresh", Question: "Move search speed?", Tickets: []string{"XY-4082", "XY-4090"},
		Hold: []string{"XY-4082"}, Options: []string{"Move them", "Keep them"},
		Actions: []store.TrackerAction{{Option: 1, From: "XY-4082", To: "XY-4090", Criteria: []string{searchFast, searchCached}}}}
	s := r.scheduler(t, 1)
	s.d.Tracker, s.d.Decisions = at, r.store
	for try := 1; try <= 2; try++ {
		a := &applying{d: d, tell: map[string][]string{}, changed: map[string][]string{}}
		if err := s.applyActions(ctx, newLoop(), a); err != nil {
			t.Fatalf("try %d: %v", try, err)
		}
		assertMovedTo4090(t, at, a)
	}
}

// assertMovedTo4090 checks both search criteria moved from XY-4082 to
// XY-4090, with no ticket filed.
func assertMovedTo4090(t *testing.T, at *actionTracker, a *applying) {
	t.Helper()
	if got := tracker.CriteriaItems(at.description("XY-4090")); !slices.Equal(got, []string{"Search finds statements", searchFast, searchCached}) {
		t.Errorf("XY-4090 criteria = %q, want both added", got)
	}
	if got := tracker.CriteriaItems(at.description("XY-4082")); !slices.Equal(got, []string{"Search finds statements by payee"}) {
		t.Errorf("XY-4082 criteria = %q, want both moved off", got)
	}
	if len(at.filed()) != 0 || len(a.tell["XY-4082"]) != 2 || len(a.changed["XY-4090"]) != 1 {
		t.Errorf("filed %+v, tell %q, changed %q; want no filing, XY-4082 told, XY-4090's change kept", at.filed(), a.tell, a.changed)
	}
}
