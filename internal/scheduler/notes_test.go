package scheduler

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
)

// section is a description with criteria as its acceptance criteria.
func section(criteria string) string {
	return "The page.\n\n## Acceptance criteria\n\n" + criteria + "\n"
}

func TestEditRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, old, now, want string
	}{
		{"adds", "* a", "* a\n* b\n* c",
			`Please add "b" and "c" to the acceptance criteria of this ticket, because afm could not edit them.`},
		{"removes", "* a\n* b", "* a",
			`Please remove "b" from the acceptance criteria of this ticket, because afm could not edit them.`},
		{"adds and removes", "* a\n* b", "* a\n* c",
			`Please add "c" to and remove "b" from the acceptance criteria of this ticket, because afm could not edit them.`},
		{"neither", "* a\n* b", "* b\n* a",
			"Please check the acceptance criteria of this ticket, which afm could not edit."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := editRequest(section(tt.old), section(tt.now)); got != tt.want {
				t.Errorf("editRequest = %q, want %q", got, tt.want)
			}
		})
	}
}

// refusingWriter is a tracker whose description writes fail.
type refusingWriter struct{ *fakeTracker }

func (refusingWriter) SetDescription(context.Context, string, string) error {
	return errors.New("the tracker said no")
}

// Criteria afm cannot write are asked for in the ticket's comment.
func TestARewriteThatCannotBeWrittenAsksAPerson(t *testing.T) {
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
			a := &applying{in: plan.Apply{Tickets: []plan.Ticket{{Key: "DEV-1", Description: section("* a")}}},
				tell: map[string][]string{}, changed: map[string][]string{}}

			s.rewrite(ctx, &loop{}, a, plan.Rewrite{Ticket: "DEV-1", Criteria: "* a\n* b"})
			s.appliedComment(ctx, a, "DEV-1")

			want := []string{`Please add "b" to the acceptance criteria of this ticket, because afm could not edit them.`}
			if got := r.tracker.commentsOn("DEV-1"); !slices.Equal(got, want) {
				t.Errorf("comments = %q, want %q", got, want)
			}
		})
	}
}
