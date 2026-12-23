package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A first-round not-run item and the entry afm suggested for it.
var notRunSkip = review.SkipSuggestion{Item: "the three _part objects were not listed in the store",
	Entry: "three part objects listed store"}

// incompleteOn is an outcome of a gate that could not run ss, and nothing else.
func incompleteOn(ss ...review.SkipSuggestion) review.Outcome {
	items := make([]string, len(ss))
	for i, s := range ss {
		items[i] = s.Item
	}
	return review.Outcome{Rounds: 1, Incomplete: strings.Join(items, "; "), Suggested: ss}
}

// gateSkipRig is a run of DEV-1 whose gate cannot run that check in
// its first review, and passes a later one only when given an allowance
// for it, as the real gate skips a reworded item it allows.
func gateSkipRig(t *testing.T) (*rig, *Scheduler, *fakeArchitect) {
	t.Helper()
	r := newRig(t, "DEV-1")
	r.gate.judge = func(in review.Input, run int) review.Outcome {
		if run == 1 || len(in.Allowed) == 0 {
			return incompleteOn(notRunSkip)
		}
		return review.Outcome{Rounds: 1, Passed: true}
	}
	a := &fakeArchitect{stallDecisions: []string{"retry"}}
	s := r.brokered(t, 1, a)
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	return r, s, a
}

// waitForGateSkipHold waits until DEV-1 is held on afm's gate skip decision.
func waitForGateSkipHold(t *testing.T, r *rig) store.PersonDecision {
	t.Helper()
	var d store.PersonDecision
	waitFor(t, "DEV-1 held on the gate skip decision", func() bool {
		all, err := r.store.TicketPersonDecisions(context.Background(), "DEV-1")
		if err != nil {
			t.Fatal(err)
		}
		all = slices.DeleteFunc(all, func(d store.PersonDecision) bool { return !gateSkipDecision(d) })
		if len(all) != 1 {
			return false
		}
		d = all[0]
		return r.ticket(t, "DEV-1").State == StateHeld
	})
	return d
}

// A review gate that could not run only items it suggested entries for
// holds the ticket on afm's own decision, not the architect's, offering to
// skip them. Choosing to skip resumes the ticket, and every later round's
// gate is given the allowance, with the item and the entry it was matched
// on, so a reworded item does not hold it again.
func TestAGateSkipAnswerAllowsTheItemInLaterRounds(t *testing.T) {
	t.Parallel()
	r, s, a := gateSkipRig(t)
	ctx := context.Background()
	done := runAsync(ctx, s)
	d := waitForGateSkipHold(t, r)

	if d.Asker != decision.AskerAfm || d.Kind != store.PersonDecisionOperator || !slices.Equal(d.Hold, []string{"DEV-1"}) {
		t.Errorf("decision = %+v, want afm's operator item holding DEV-1", d)
	}
	if !strings.Contains(d.Question, notRunSkip.Item) || d.Options[0] != GateSkipOptionSkip {
		t.Errorf("decision %q with options %q, want it to name the item and offer the skip first", d.Question, d.Options)
	}
	if got := gateSkipItems(d); !slices.Equal(got, []review.SkipSuggestion{notRunSkip}) {
		t.Errorf("items read back = %+v, want %+v", got, notRunSkip)
	}
	if len(a.stallsSeen()) != 0 {
		t.Errorf("the architect was asked about %d stalls, want none", len(a.stallsSeen()))
	}

	wantNoNotes(t, r, "DEV-1")
	r.answerAndApply(t, d.ID)
	waitForTicket(t, r, "DEV-1", StateDone, "")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantNoNotes(t, r, "DEV-1")
	r.gate.mu.Lock()
	inputs := slices.Clone(r.gate.inputs)
	r.gate.mu.Unlock()
	want := []review.Allowance{{Decision: d.ID, Item: notRunSkip.Item, Entry: notRunSkip.Entry}}
	if len(inputs) < 2 || len(inputs[0].Allowed) != 0 || !slices.Equal(inputs[len(inputs)-1].Allowed, want) {
		t.Errorf("gate inputs' allowances = %v, want none in the first and %+v in the last", allowedOf(inputs), want)
	}
}

// wantNoNotes checks nothing about how afm runs was said on the ticket:
// only its pull request and its merge may be.
func wantNoNotes(t *testing.T, r *rig, key string) {
	t.Helper()
	for _, c := range r.tracker.commentsOn(key) {
		if !strings.HasPrefix(c, "Pull request opened: ") && !strings.HasPrefix(c, "Merged: ") {
			t.Errorf("comment on %s: %q, want none", key, c)
		}
	}
}

func allowedOf(ins []review.Input) [][]review.Allowance {
	var out [][]review.Allowance
	for _, in := range ins {
		out = append(out, in.Allowed)
	}
	return out
}

// Keeping the ticket held leaves it held and gives no allowance.
func TestAGateSkipAnswerToKeepItHeldKeepsItHeld(t *testing.T) {
	t.Parallel()
	r, s, _ := gateSkipRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s)
	d := waitForGateSkipHold(t, r)
	if _, err := decision.Answer(ctx, r.store, d.ID, "2", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the decision applied", func() bool {
		got, err := r.store.PersonDecisionByID(ctx, d.ID)
		return err == nil && !got.AppliedAt.IsZero()
	})
	if got := r.ticket(t, "DEV-1").State; got != StateHeld {
		t.Errorf("DEV-1 is %s, want held", got)
	}
	d, err := r.store.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := gateAllowances([]store.PersonDecision{d}); len(got) != 0 {
		t.Errorf("allowances = %+v, want none", got)
	}
	wantNoNotes(t, r, "DEV-1")
	cancel()
	_ = finish(t, done)
}

// A gate that could not run an item with no suggested entry, such as one
// naming a gate_must_run check, is not offered for skipping: the stall goes
// to the architect as before.
func TestAMustRunGapIsNotOfferedForSkipping(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.gate.judge = func(review.Input, int) review.Outcome {
		out := incompleteOn(notRunSkip)
		out.Incomplete = "make test (no DB); " + out.Incomplete
		return out
	}
	a := &fakeArchitect{stallDecisions: []string{"hold"}}
	s := r.brokered(t, 1, a)
	s.d.Decisions = r.store
	planned(s, "DEV-1")
	if err := s.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(a.stallsSeen()) != 1 {
		t.Errorf("the architect was asked about %d stalls, want 1", len(a.stallsSeen()))
	}
	ds, err := r.store.TicketPersonDecisions(context.Background(), "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(ds, gateSkipDecision) {
		t.Errorf("decisions = %+v, want no gate skip decision", ds)
	}
}

// The skip answer says what later rounds match an item by, and promises no
// match whatever the wording, which matching by words cannot keep.
func TestGateSkipOptionSaysWhatItCovers(t *testing.T) {
	if strings.Contains(GateSkipOptionSkip, "however") {
		t.Errorf("skip option %q promises a match however the gate words it", GateSkipOptionSkip)
	}
	for _, want := range []string{"words", "check", "latest version", "still holds"} {
		if !strings.Contains(GateSkipOptionSkip, want) {
			t.Errorf("skip option %q does not say %q", GateSkipOptionSkip, want)
		}
	}
	if q := gateSkipQuestion("DEV-1", []review.SkipSuggestion{notRunSkip}); strings.Contains(q, "even worded differently") {
		t.Errorf("question %q promises a match however it is worded", q)
	}
}

// A skip answered before the option was reworded still allows its items.
func TestAnEarlierWordedSkipAnswerStillAllows(t *testing.T) {
	d := store.PersonDecision{ID: 5, Asker: decision.AskerAfm, Question: gateSkipQuestion("DEV-1", []review.SkipSuggestion{notRunSkip}),
		Tickets: []string{"DEV-1"}, State: store.PersonDecisionAnswered, Answer: 1,
		Options: []string{gateSkipOptionSkipBefore, gateSkipOptionHold}}
	want := []review.Allowance{{Decision: 5, Item: notRunSkip.Item, Entry: notRunSkip.Entry}}
	if got := gateAllowances([]store.PersonDecision{d}); !slices.Equal(got, want) {
		t.Errorf("allowances = %+v, want %+v", got, want)
	}
}
