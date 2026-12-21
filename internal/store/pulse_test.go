package store

import (
	"context"
	"testing"
)

// RecentEvents is a run's newest events, at most n, oldest first, and no
// other run's.
func TestRecentEventsAreTheNewestOldestFirst(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	var runs [2]Run
	for i := range runs {
		r, err := s.CreateRun(ctx, Run{Epic: "E-1", StartedBy: "n", State: RunRunning})
		if err != nil {
			t.Fatal(err)
		}
		runs[i] = r
	}
	for i := range 5 {
		for _, r := range runs {
			if _, err := s.AppendEvent(ctx, Event{RunID: r.ID, Kind: "k", Subject: string(rune('a' + i))}); err != nil {
				t.Fatal(err)
			}
		}
	}
	evs, err := s.RecentEvents(ctx, runs[0].ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, e := range evs {
		if e.RunID != runs[0].ID {
			t.Errorf("event %d is run %d's", e.ID, e.RunID)
		}
		got += e.Subject
	}
	if got != "cde" {
		t.Errorf("recent subjects = %q; want cde", got)
	}
}

// The pulse holds still while nothing moves and moves with each thing
// Home shows: a run's event, its state, a ticket, an intake's stage and
// event, a question answered, and a followed document's read.
func TestPulseMovesWithWhatHomeShows(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	pulse := func() string {
		t.Helper()
		p, err := s.Pulse(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	last := pulse()
	if again := pulse(); again != last {
		t.Fatalf("pulse moved with nothing changed: %q then %q", last, again)
	}
	r, err := s.CreateRun(ctx, Run{Epic: "E-1", StartedBy: "n", State: RunPlanned})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd", Version: "1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		what string
		do   func() error
	}{
		{"a run's state", func() error { return s.SetRunState(ctx, r.ID, RunRunning) }},
		{"a run's event", func() error { _, err := s.AppendEvent(ctx, Event{RunID: r.ID, Kind: "k", Subject: "T-1"}); return err }},
		{"a ticket", func() error { return s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "T-1", State: TicketBuilding}) }},
		{"a ticket's state", func() error { return s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "T-1", State: "review"}) }},
		{"an intake's stage", func() error { return s.SetIntakeStage(ctx, doc.ID, "reviewing", "") }},
		{"an intake's event", func() error {
			_, err := s.AppendIntakeEvent(ctx, IntakeEvent{IntakeID: doc.ID, Kind: "agent_text"})
			return err
		}},
		{"an intake failing", func() error { return s.SetIntakeStage(ctx, doc.ID, "reviewing", "boom") }},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.what, err)
		}
		now := pulse()
		if now == last {
			t.Errorf("pulse held still after %s", st.what)
		}
		last = now
	}
}
