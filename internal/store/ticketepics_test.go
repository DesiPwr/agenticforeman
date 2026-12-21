package store

import (
	"context"
	"errors"
	"maps"
	"testing"
)

// A ticket's epic as the tracker reported it is kept, an empty one too, so
// a ticket with no epic is not asked about again; a later read replaces it.
func TestTicketEpicsAreKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openTest(t)
	if err := st.SaveTicketEpics(ctx, map[string]string{"XY-3772": "XY-3661", "XY-1": ""}); err != nil {
		t.Fatal(err)
	}
	got, err := st.TicketEpics(ctx, []string{"XY-3772", "XY-1", "XY-2"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"XY-3772": "XY-3661", "XY-1": ""}; !maps.Equal(got, want) {
		t.Errorf("TicketEpics = %v; want %v, XY-2 never read", got, want)
	}
	if err := st.SaveTicketEpics(ctx, map[string]string{"XY-1": "XY-9"}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.TicketEpics(ctx, []string{"XY-1"}); err != nil || got["XY-1"] != "XY-9" {
		t.Errorf("after a new read = %v, %v; want XY-9", got, err)
	}
	if got, err := st.TicketEpics(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no keys = %v, %v; want none", got, err)
	}
}

// A ticket's latest attempt is its row in the newest run that has it.
func TestLatestTicketIsTheNewestRunsAttempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openTest(t)
	held, merged := createRun(t, st), createRun(t, st)
	for _, tk := range []Ticket{{RunID: held.ID, Key: "XY-3771", State: "held"}, {RunID: merged.ID, Key: "XY-3771", State: "done"}} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.LatestTicket(ctx, "XY-3771"); err != nil || got.RunID != merged.ID || got.State != "done" {
		t.Errorf("LatestTicket = %+v, %v; want run %d's done", got, err, merged.ID)
	}
	if _, err := st.LatestTicket(ctx, "XY-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a ticket in no run = %v; want not found", err)
	}
}
