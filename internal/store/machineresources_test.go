package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Each worker's whole report is kept beside its figures, listed
// from a time on, oldest first.
func TestMachineResourcesAreKeptAndListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	for i, body := range []string{`{"n":1}`, `{"n":2}`, `{"n":3}`} {
		if err := s.AddMachineResources(ctx, MachineResources{MachineID: m.ID, At: figuresAt.Add(time.Duration(i) * time.Hour), Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListMachineResources(ctx, m.ID, figuresAt.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Body != `{"n":2}` || got[1].Body != `{"n":3}` || !got[0].At.Equal(figuresAt.Add(time.Hour)) {
		t.Errorf("listed %+v; want the last two, oldest first", got)
	}
	latest, err := s.LatestMachineResources(ctx, m.ID)
	if err != nil || latest.Body != `{"n":3}` {
		t.Errorf("latest = %+v, %v; want the third", latest, err)
	}
	if _, err := s.LatestMachineResources(ctx, mustMachine(t, s, "quiet").ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("latest of a machine with none: err = %v; want ErrNotFound", err)
	}
	if err := s.AddMachineResources(ctx, MachineResources{MachineID: 999, At: figuresAt, Body: "{}"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a report of an unknown machine: err = %v; want ErrNotFound", err)
	}
}

// History older than the retention is pruned, figures and
// reports alike, every machine's.
func TestMachineHistoryOlderThanTheRetentionIsPruned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	for _, at := range []time.Time{figuresAt.Add(-8 * 24 * time.Hour), figuresAt.Add(-6 * 24 * time.Hour), figuresAt} {
		if _, err := s.AddMachineFigures(ctx, MachineFigures{MachineID: m.ID, At: at}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddMachineResources(ctx, MachineResources{MachineID: m.ID, At: at, Body: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	before := figuresAt.Add(-7 * 24 * time.Hour)
	if n, err := s.PruneMachineFigures(ctx, before); err != nil || n != 1 {
		t.Errorf("PruneMachineFigures = %d, %v; want 1 pruned", n, err)
	}
	if n, err := s.PruneMachineResources(ctx, before); err != nil || n != 1 {
		t.Errorf("PruneMachineResources = %d, %v; want 1 pruned", n, err)
	}
	figures, err := s.ListMachineFigures(ctx, m.ID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	reports, err := s.ListMachineResources(ctx, m.ID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(figures) != 2 || len(reports) != 2 {
		t.Errorf("kept %d figures and %d reports; want the 2 within the retention", len(figures), len(reports))
	}
}

// An alert is raised once, not again while it is open, and
// clears; once cleared the next low figure raises it again.
func TestMachineAlertsAreRaisedOnceAndClear(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	raised, err := s.RaiseMachineAlert(ctx, MachineAlert{MachineID: m.ID, Figure: "disk", Text: "ann-mbp: free disk is 5 GB, under its limit of 20 GB"})
	if err != nil || !raised {
		t.Fatalf("first raise = %v, %v; want raised", raised, err)
	}
	again, err := s.RaiseMachineAlert(ctx, MachineAlert{MachineID: m.ID, Figure: "disk", Text: "ann-mbp: free disk is 4 GB, under its limit of 20 GB"})
	if err != nil || again {
		t.Errorf("raise while open = %v, %v; want not raised again", again, err)
	}
	if _, err := s.RaiseMachineAlert(ctx, MachineAlert{MachineID: m.ID, Figure: "memory", Text: "low memory"}); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenMachineAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 2 || open[0].Figure != "disk" || open[0].Text != "ann-mbp: free disk is 5 GB, under its limit of 20 GB" || open[0].RaisedAt.IsZero() {
		t.Fatalf("open = %+v; want disk then memory, disk as first raised", open)
	}
	cleared, err := s.ClearMachineAlert(ctx, m.ID, "disk")
	if err != nil || !cleared {
		t.Errorf("clear = %v, %v; want cleared", cleared, err)
	}
	if cleared, err := s.ClearMachineAlert(ctx, m.ID, "disk"); err != nil || cleared {
		t.Errorf("clear twice = %v, %v; want nothing to clear", cleared, err)
	}
	if open, _ = s.OpenMachineAlerts(ctx); len(open) != 1 || open[0].Figure != "memory" {
		t.Errorf("open after clearing disk = %+v; want memory alone", open)
	}
	if raised, _ := s.RaiseMachineAlert(ctx, MachineAlert{MachineID: m.ID, Figure: "disk", Text: "low again"}); !raised {
		t.Error("a cleared alert was not raised again")
	}
}

// A slot suggestion is raised once while unanswered, and answered
// once.
func TestMachineSuggestionsAreNotRepeatedWhileUnanswered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	sug := MachineSuggestion{MachineID: m.ID, From: 3, To: 5, Why: "it could afford 5 to 6 for 24 hours"}
	first, raised, err := s.RaiseMachineSuggestion(ctx, sug)
	if err != nil || !raised || first.ID == 0 {
		t.Fatalf("raise = %+v, %v, %v; want raised with an id", first, raised, err)
	}
	if _, raised, err := s.RaiseMachineSuggestion(ctx, sug); err != nil || raised {
		t.Errorf("raise while unanswered = %v, %v; want not repeated", raised, err)
	}
	open, err := s.OpenMachineSuggestions(ctx)
	if err != nil || len(open) != 1 || open[0].To != 5 || open[0].From != 3 {
		t.Fatalf("open = %+v, %v; want the one", open, err)
	}
	if err := s.AnswerMachineSuggestion(ctx, first.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerMachineSuggestion(ctx, first.ID, "dismiss"); !errors.Is(err, ErrNotFound) {
		t.Errorf("answer twice: err = %v; want ErrNotFound", err)
	}
	if open, _ := s.OpenMachineSuggestions(ctx); len(open) != 0 {
		t.Errorf("open after the answer = %+v; want none", open)
	}
	if _, raised, _ := s.RaiseMachineSuggestion(ctx, sug); !raised {
		t.Error("a new suggestion after the answer was not raised")
	}
}

// A machine's last answer to a suggestion, accept or dismiss, is
// remembered; one never answered is a miss.
func TestTheLastAnswerToAMachineSuggestionIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	m := mustMachine(t, s, "ann-mbp")
	if _, err := s.LastMachineSuggestionAnswer(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("never answered: err = %v; want ErrNotFound", err)
	}
	sug, _, err := s.RaiseMachineSuggestion(ctx, MachineSuggestion{MachineID: m.ID, From: 3, To: 1, Why: "below"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LastMachineSuggestionAnswer(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("open, unanswered: err = %v; want ErrNotFound", err)
	}
	if err := s.AnswerMachineSuggestion(ctx, sug.ID, "dismiss"); err != nil {
		t.Fatal(err)
	}
	at, err := s.LastMachineSuggestionAnswer(ctx, m.ID)
	if err != nil || !at.Equal(fixedNow) {
		t.Errorf("last answer = %v, %v; want the store's now, %v", at, err, fixedNow)
	}
	// A later answer is the last.
	s.now = func() time.Time { return fixedNow.Add(time.Hour) }
	sug, _, err = s.RaiseMachineSuggestion(ctx, MachineSuggestion{MachineID: m.ID, From: 3, To: 1, Why: "below"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerMachineSuggestion(ctx, sug.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	if at, err := s.LastMachineSuggestionAnswer(ctx, m.ID); err != nil || !at.Equal(fixedNow.Add(time.Hour)) {
		t.Errorf("last answer = %v, %v; want the later one", at, err)
	}
	other := mustMachine(t, s, "bo-mini")
	if _, err := s.LastMachineSuggestionAnswer(ctx, other.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another machine's answer counted: err = %v", err)
	}
}
