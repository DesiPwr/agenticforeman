package pushcheck

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket granted invoice-api by the architect in run
// A, where its branch changed it, the ticket was moved out by a resume and
// planned again into run B, whose plan grants it nothing there. Starting in
// run B carries the lease over, so its push is not refused.
func TestARePlannedTicketPushesWhatAnEarlierRunGrantedIt(t *testing.T) {
	ctx := context.Background()
	_, st, a := setup(t)
	dir := repo(t)
	mine, err := st.RequestLease(ctx, store.Lease{RunID: a, Surface: "invoice-api", TicketKey: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLeaseState(ctx, a, mine.ID, store.LeaseGranted, "the architect granted it"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "api/new.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "edit under run A's lease")
	if err := st.SaveTicket(ctx, store.Ticket{RunID: a, Key: "DEV-2", State: "moved", Branch: "afm/dev-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReleaseTicketLeases(ctx, a, "DEV-2", "ticket left building"); err != nil {
		t.Fatal(err)
	}

	b, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: b.ID, Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantProducedLeases(ctx, b.ID, "DEV-2"); err != nil {
		t.Fatalf("GrantProducedLeases in run B = %v", err)
	}
	c, err := New(st, b.ID, "main", "origin")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check in run B = %v, want nil: run A granted the surface", err)
	}
}
