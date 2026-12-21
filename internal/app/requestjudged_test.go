package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// How the architect judged a ticket request shows on the ticket's
// timeline, and so in the run's activity, as the architect's step: applied
// without a person, or put to one with its recommendation.
func TestAJudgedTicketRequestShowsInTheActivity(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		body, title string
	}{
		{`{"decision_id":4,"ticket":"DEV-28","applied":true,"reason":"a cleanup ticket that changes no requirement clause: tidy-up"}`,
			"Ticket request applied without a person"},
		{`{"decision_id":4,"ticket":"DEV-28","recommended":2,"reason":"the architect recommends option 2"}`, "Ticket request put to a person"},
	} {
		f := newBackendFixture(t)
		ctx := context.Background()
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventRequestJudged, Subject: "DEV-28", Body: tt.body}); err != nil {
			t.Fatal(err)
		}
		s := stepTitled(t, f, tt.title)
		if !strings.Contains(s.Detail, "decision 4") || s.Actor.Role != "architect" {
			t.Errorf("step = %+v, want the decision named and the architect as actor", s)
		}
	}
}

// stepTitled is DEV-28's timeline step titled title.
func stepTitled(t *testing.T, f *backendFixture, title string) api.TimelineStep {
	t.Helper()
	steps, err := f.b.TicketTimeline(context.Background(), api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Title == title {
			return s
		}
	}
	t.Fatalf("steps = %+v, want %q", steps, title)
	return api.TimelineStep{}
}
