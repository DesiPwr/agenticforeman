package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// section is a description with criteria as its acceptance criteria.
func section(criteria string) string {
	return "The page.\n\n## Acceptance criteria\n\n" + criteria + "\n"
}

// refusingWriter is a tracker whose description writes fail.
type refusingWriter struct{ *fakeTracker }

func (refusingWriter) SetDescription(context.Context, string, string) error {
	return errors.New("the tracker said no")
}

// pendingEdits are the criteria edits waiting for the operator, each as
// "ticket +added -removed".
func pendingEdits(t *testing.T, r *rig) []string {
	t.Helper()
	edits, err := r.store.OpenCriteriaEdits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range edits {
		if e.Why == "" || e.RunID != r.runID {
			t.Errorf("edit %+v, want why it failed and the run that met it", e)
		}
		out = append(out, fmt.Sprintf("%s +%s -%s", e.Ticket, strings.Join(e.Add, ","), strings.Join(e.Remove, ",")))
	}
	return out
}

// Criteria afm cannot write are kept for the operator, once, and the
// ticket gets no comment about them.
func TestARewriteThatCannotBeWrittenWaitsForTheOperator(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		tracker func(*fakeTracker) Tracker
	}{
		{"the tracker cannot rewrite", func(f *fakeTracker) Tracker { return f }},
		{"the write fails", func(f *fakeTracker) Tracker { return refusingWriter{f} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			s := r.scheduler(t, 1)
			s.d.Tracker = tt.tracker(r.tracker)
			// Met twice by the run.
			for range 2 {
				a := &applying{in: plan.Apply{Tickets: []plan.Ticket{{Key: "DEV-1", Description: section("* a\n* b")}}},
					tell: map[string][]string{}, changed: map[string][]string{}}
				s.rewrite(ctx, &loop{}, a, plan.Rewrite{Ticket: "DEV-1", Criteria: "* a\n* c"})
				if len(a.changed["DEV-1"]) != 0 {
					t.Errorf("to comment = %q, want nothing", a.changed["DEV-1"])
				}
			}

			if got, want := pendingEdits(t, r), []string{"DEV-1 +c -b"}; !slices.Equal(got, want) {
				t.Errorf("pending = %q, want %q", got, want)
			}
		})
	}
}

// A tracker with no criteria write leaves a moved criterion to the operator,
// ticket by ticket.
func TestAMoveOnATrackerThatCannotEditWaitsForTheOperator(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 1)

	err := s.moveCriterion(context.Background(), store.PersonDecision{ID: 1},
		decision.Request{Ticket: "DEV-1", Criterion: "a", MoveTo: []string{"DEV-2"}}, "", false)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := pendingEdits(t, r), []string{"DEV-2 +a -", "DEV-1 + -a"}; !slices.Equal(got, want) {
		t.Errorf("pending = %q, want %q", got, want)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if got := r.tracker.commentsOn(key); len(got) != 0 {
			t.Errorf("comments on %s = %q, want none", key, got)
		}
	}
}
