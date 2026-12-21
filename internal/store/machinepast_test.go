package store

import (
	"context"
	"testing"
)

// Placement weighs each machine's past tickets of a repo, so the
// store lists a repo's tickets in the states asked for, across runs, each
// with the body of its last placed event, "" for one never placed.
func TestPlacedTicketsListARepoAcrossRunsWithWhereEachWasPlaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first, err := s.CreateRun(ctx, Run{Repo: "o/web", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateRun(ctx, Run{Repo: "o/web", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateRun(ctx, Run{Repo: "o/api", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	save := func(run int64, key, state string) {
		t.Helper()
		if err := s.SaveTicket(ctx, Ticket{RunID: run, Key: key, State: state}); err != nil {
			t.Fatal(err)
		}
	}
	place := func(run int64, key, body string) {
		t.Helper()
		if _, err := s.AppendEvent(ctx, Event{RunID: run, Kind: "placed", Subject: key, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	save(first.ID, "W-1", "review")
	place(first.ID, "W-1", `{"machine":"conductor"}`)
	place(first.ID, "W-1", `{"machine":"ann-mbp"}`)
	save(first.ID, "W-2", "stalled")
	save(second.ID, "W-3", "building")
	place(second.ID, "W-3", `{"machine":"ann-mbp"}`)
	save(other.ID, "A-1", "review")
	place(other.ID, "A-1", `{"machine":"ann-mbp"}`)
	// W-1's placement in another run is not W-1's in this one.
	place(second.ID, "W-1", `{"machine":"bob-mini"}`)

	got, err := s.PlacedTickets(ctx, "o/web", "placed", "review", "stalled")
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ key, state, placed string }
	var rows []row
	for _, p := range got {
		rows = append(rows, row{p.Key, p.State, p.Placed})
	}
	want := []row{{"W-1", "review", `{"machine":"ann-mbp"}`}, {"W-2", "stalled", ""}}
	if len(rows) != len(want) || rows[0] != want[0] || rows[1] != want[1] {
		t.Errorf("PlacedTickets = %+v; want %+v", rows, want)
	}
	if !got[0].StartedAt.Equal(fixedNow) {
		t.Errorf("started at %v; want the ticket's own times kept", got[0].StartedAt)
	}
}
