package store

import (
	"context"
	"testing"
)

// TestCountPlanEvents counts a ticket's events of a kind with a field set
// across the runs of its plan in its repo, as afm counts its host-side
// retries: not another plan's, another repo's, another ticket's,
// another kind's, or one without the field.
func TestCountPlanEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first, later, elsewhere, replanned := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/other"),
		newRepoRun(t, s, "o/afm")
	samePlan(t, s, later, first)
	samePlan(t, s, elsewhere, first)
	for _, r := range []Run{first, later, elsewhere, replanned} {
		if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-1", State: "stalled"}); err != nil {
			t.Fatal(err)
		}
	}
	add := func(r Run, kind, subject, body string) {
		t.Helper()
		if _, err := s.AppendEvent(ctx, Event{RunID: r.ID, Kind: kind, Subject: subject, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	add(first, "stall_retry", "DEV-1", `{"host":"timed out"}`)
	add(later, "stall_retry", "DEV-1", `{"host":"killed"}`)
	add(later, "stall_retry", "DEV-1", `{"decision":"architect"}`)
	add(later, "stall_retry", "DEV-1", `not json`)
	add(later, "stall_held", "DEV-1", `{"host":"timed out"}`)
	add(later, "stall_retry", "DEV-2", `{"host":"timed out"}`)
	add(elsewhere, "stall_retry", "DEV-1", `{"host":"timed out"}`)
	add(replanned, "stall_retry", "DEV-1", `{"host":"timed out"}`)
	tests := []struct {
		name string
		run  Run
		want int
	}{
		{"the first run", first, 2},
		{"a later run of the plan", later, 2},
		{"another repo's run", elsewhere, 1},
		{"a new plan", replanned, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, err := s.CountPlanEvents(ctx, tt.run.ID, "DEV-1", "stall_retry", "host")
			if err != nil {
				t.Fatal(err)
			}
			if n != tt.want {
				t.Errorf("CountPlanEvents = %d, want %d", n, tt.want)
			}
		})
	}
}
