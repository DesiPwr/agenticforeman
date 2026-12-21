package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// A ticket whose build reached review in one run leaves every other run of
// its repo that has it only resumed, as one run can have a ticket while another
// builds it. Other states, and the same key in another repo,
// stay.
func TestLeaveResumedElsewhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	built, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/api"})
	resumed, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/api"})
	held, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunStopped, Repo: "o/api"})
	web, _ := s.CreateRun(ctx, Run{Epic: "A", State: RunRunning, Repo: "o/web"})
	save := func(runID int64, state string, pr int) {
		t.Helper()
		if err := s.SaveTicket(ctx, Ticket{RunID: runID, Key: "DEV-1", State: state, PR: pr}); err != nil {
			t.Fatal(err)
		}
	}
	save(built.ID, "review", 9)
	save(resumed.ID, TicketResumed, 0)
	save(held.ID, "held", 0)
	save(web.ID, TicketResumed, 0)
	left, err := s.LeaveResumedElsewhere(ctx, built.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left, []int64{resumed.ID}) {
		t.Errorf("left runs %v, want only run %d", left, resumed.ID)
	}
	if _, err := s.GetTicket(ctx, resumed.ID, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the resumed row: err = %v, want it gone", err)
	}
	for _, id := range []int64{built.ID, held.ID, web.ID} {
		if _, err := s.GetTicket(ctx, id, "DEV-1"); err != nil {
			t.Errorf("run %d's row: %v, want it kept", id, err)
		}
	}
	if left, err := s.LeaveResumedElsewhere(ctx, built.ID, "DEV-1"); err != nil || len(left) != 0 {
		t.Errorf("again: %v, %v; want nothing left to leave", left, err)
	}
}
