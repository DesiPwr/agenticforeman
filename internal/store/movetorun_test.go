package store

import (
	"context"
	"slices"
	"testing"
)

// moveRow is a run in state run holding DEV-1 in state, and whether a new
// plan with DEV-1 moves it.
type moveRow struct {
	run   string
	state string
	moves bool
}

var moveRows = []moveRow{
	{RunRunning, "queued", true},
	{RunRunning, "held", true},
	{RunRunning, "stalled", true},
	{RunRunning, TicketResumed, true},
	{RunStopped, TicketInterrupted, true},
	{RunStopped, TicketBuilding, true},
	{RunRunning, TicketBuilding, false},
	{RunRunning, "review", false},
	{RunFinished, "done", false},
}

// saveMoveRows saves each row in a run of its own, returning the runs
// whose rows move and those building in a running run.
func saveMoveRows(t *testing.T, s *Store) (ids, moves, building []int64) {
	t.Helper()
	ctx := context.Background()
	for _, row := range moveRows {
		r, err := s.CreateRun(ctx, Run{Epic: "A", State: row.run, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-1", State: row.state}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
		if row.moves {
			moves = append(moves, r.ID)
		}
		if row.run == RunRunning && row.state == TicketBuilding {
			building = append(building, r.ID)
		}
	}
	return ids, moves, building
}

// A ticket planned in a new run moves out of every other run that holds it
// without building it, each row naming the new run; one building in a
// running run, or in review or done, stays, and BuildingElsewhere names
// the running run it builds in.
func TestMoveTicketToRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	ids, want, building := saveMoveRows(t, s)
	to, err := s.CreateRun(ctx, Run{Epic: "A", State: RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.BuildingElsewhere(ctx, to.ID, "DEV-1")
	if err != nil || !slices.Equal(got, building) {
		t.Errorf("BuildingElsewhere = %v, %v; want %v", got, err, building)
	}
	moved, err := s.MoveTicketToRun(ctx, to.ID, "DEV-1")
	slices.Sort(moved)
	if err != nil || !slices.Equal(moved, want) {
		t.Fatalf("MoveTicketToRun = %v, %v; want %v", moved, err, want)
	}
	for i, row := range moveRows {
		tk, err := s.GetTicket(ctx, ids[i], "DEV-1")
		if err != nil {
			t.Fatal(err)
		}
		if moved := tk.State == TicketMoved && tk.MovedTo == to.ID; moved != row.moves {
			t.Errorf("%s in a %s run = %s moved to %d; want moved %v", row.state, row.run, tk.State, tk.MovedTo, row.moves)
		}
	}
}
