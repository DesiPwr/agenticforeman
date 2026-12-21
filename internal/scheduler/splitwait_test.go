package scheduler

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// recordSplit writes the step applying a split records: split was split
// off source and linked as blocking it (moveCriterion).
func recordSplit(t *testing.T, r *rig, source, split string) {
	t.Helper()
	body, err := json.Marshal(appliedBody{Decision: 62, Ticket: source, Step: StepLinked, Filed: split,
		Detail: "Split off: linked " + split + " as blocking " + source + "."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.AppendEvent(context.Background(), store.Event{RunID: r.runID, Kind: EventDecisionApplied, Subject: source, Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// builtFirst fails unless DEV-2 built and merged, and DEV-1 waits only for
// its tracker blocker DEV-2, which the fake tracker never clears: neither
// is held for a person.
func builtFirst(t *testing.T, r *rig) {
	t.Helper()
	for _, key := range []string{"DEV-2", "DEV-1"} {
		if tk := r.ticket(t, key); tk.State != StateDone {
			t.Errorf("%s is %s (%s), want done", key, tk.State, tk.Waits)
		}
	}
	// DEV-1 waited only for its blocker, so it started once DEV-2 merged
	// and the tracker listed it ready.
	var order []string
	for len(r.builder.startedCh) > 0 {
		order = append(order, <-r.builder.startedCh)
	}
	if want := []string{"DEV-2", "DEV-1"}; !slices.Equal(order, want) {
		t.Errorf("builds started %v, want %v", order, want)
	}
}

// noMergeWaitOn fails when key was ever recorded waiting for other to merge.
func noMergeWaitOn(t *testing.T, r *rig, key, other string) {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventMergeWaiting)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if strings.Contains(e.Body, other) {
			t.Errorf("%s recorded %s, want no wait for %s, the ticket it was split off", key, e.Body, other)
		}
	}
}

// The split
// blocks its source in the tracker and merges first, so a plan that has
// the split waiting for its source to merge does not hold it. Neither
// ticket is held: the split builds and merges, then its source does, and
// the run never records the split waiting for its source.
func TestASplitNeverWaitsForTheTicketItCameFromToMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	r.tracker.block(readyTicket("DEV-1"), "DEV-2")
	recordSplit(t, r, "DEV-1", "DEV-2")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}}}, nil)

	if err := finish(t, runAsync(ctx, r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}

	builtFirst(t, r)
	noMergeWaitOn(t, r, "DEV-2", "DEV-1")
	if evs := mustEvents(t, r, EventWaitRefused); len(evs) != 0 {
		t.Errorf("refused waits %+v, want none: the split never waits for its source, so there is no cycle", evs)
	}
}

const needsSourceReport = "I cannot go on.\n\n```afm-report\n{\"status\": \"blocked\", \"summary\": \"needs DEV-1 merged first: its screen is not on main\"}\n```"

// The split's builder reporting it needs its own source merged
// is refused back to it with the reason, in its own session, rather than
// put to wait for a merge that waits for the split itself.
func TestASplitsBuilderWaitingForItsSourceIsRefusedBackToIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	r.tracker.block(readyTicket("DEV-1"), "DEV-2")
	recordSplit(t, r, "DEV-1", "DEV-2")
	r.builder.scripts["DEV-2"] = []turn{{text: needsSourceReport}, {text: doneReport}}
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}}, nil)

	if err := finish(t, runAsync(ctx, r.planned(t, 2, p))); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if tk := r.ticket(t, "DEV-2"); tk.State != StateDone {
		t.Errorf("DEV-2 is %s (%s), want done", tk.State, tk.Waits)
	}
	i := slices.IndexFunc(r.builder.resumes, func(req runtime.Request) bool { return keyOf(req.Dir) == "DEV-2" })
	if i < 0 {
		t.Fatalf("resumes = %+v, want DEV-2's builder told its wait is refused", r.builder.resumes)
	}
	got := r.builder.resumes[i].Prompt
	for _, want := range []string{"DEV-2 was split off DEV-1", "blocks DEV-1", "merges first", "does not wait for DEV-1 to merge"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt %q, want it to say %q", got, want)
		}
	}
	noMergeWaitOn(t, r, "DEV-2", "DEV-1")
	if evs := mustEvents(t, r, EventSplitWaitRefused); len(evs) != 1 || evs[0].Subject != "DEV-2" {
		t.Errorf("split wait refusals %+v, want one on DEV-2", evs)
	}
}

// A hold one way and a tracker blocker the other is a cycle afm
// settles itself, as the hold gives way to the tracker's order: the
// waiting ticket goes on, and no person is asked.
func TestAHoldAgainstATrackerBlockerGivesWayWithoutAPerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	r.tracker.block(readyTicket("DEV-1"), "DEV-2")
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2", DependsOn: []string{"DEV-1"}}}, nil)
	s := r.planned(t, 2, p)
	s.d.Decisions = r.store

	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	builtFirst(t, r)
	if ds, err := r.store.RepoOpenPersonDecisions(ctx, r.runID); err != nil || len(ds) != 0 {
		t.Errorf("open decisions %+v, %v; want none: afm settled the cycle", ds, err)
	}
}

// Once the operator answers a wait-cycle decision, a later poll,
// or a later start of the run, that meets the same cycle before the answer
// is applied, or after an answer that leaves it, asks nothing again.
func TestAnAnsweredWaitCycleIsNotAskedAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}}, nil))
	s.d.Decisions = r.store
	cycle := []waitEdge{{from: "DEV-2", to: "DEV-1", kind: waitMerge, inLine: true}, {from: "DEV-1", to: "DEV-2", kind: waitBlocker}}

	s.breakCycle(ctx, newLoop(), cycle, waitEdge{}, false, nil)
	ds, err := r.store.RepoOpenPersonDecisions(ctx, r.runID)
	if err != nil || len(ds) != 1 {
		t.Fatalf("open decisions %+v, %v; want one naming the cycle", ds, err)
	}
	if _, err := decision.Answer(ctx, r.store, ds[0].ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	s.breakCycle(ctx, newLoop(), cycle, waitEdge{}, false, nil)

	if filed := mustEvents(t, r, decision.EventFiled); len(filed) != 1 {
		t.Errorf("decisions filed %+v, want only the first: the cycle was answered", filed)
	}
}

// A merge wait one way and a tracker blocker the other that afm
// can end neither of is named as a decision for the operator, naming both
// tickets, once, and holding neither for it.
func TestAWaitAgainstATrackerBlockerAfmCannotEndIsAnOperatorDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.planned(t, 2, plan.Derive(nil, []plan.Ticket{{Key: "DEV-1"}, {Key: "DEV-2"}}, nil))
	s.d.Decisions = r.store
	l := newLoop()
	cycle := []waitEdge{{from: "DEV-2", to: "DEV-1", kind: waitMerge, inLine: true}, {from: "DEV-1", to: "DEV-2", kind: waitBlocker}}

	s.breakCycle(ctx, l, cycle, waitEdge{}, false, nil)
	s.breakCycle(ctx, l, cycle, waitEdge{}, false, nil)

	ds, err := r.store.RepoOpenPersonDecisions(ctx, r.runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("open decisions %+v, want one naming the cycle", ds)
	}
	d := ds[0]
	if d.Kind != store.PersonDecisionOperator || !slices.Equal(d.Tickets, []string{"DEV-1", "DEV-2"}) || len(d.Hold) != 0 {
		t.Errorf("decision %+v, want an operator decision on DEV-1 and DEV-2 holding neither", d)
	}
	for _, want := range []string{"DEV-2 waits for DEV-1 to merge", "DEV-1 waits for its blocker DEV-2"} {
		if !strings.Contains(d.Question, want) {
			t.Errorf("question %q, want it to name %q", d.Question, want)
		}
	}
}
