package store

import (
	"context"
	"testing"
)

// A ticket no kept project can build is kept, once, with the repo it
// needs, until a plan places it.
func TestUnplacedTicketsAreKeptUntilPlaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	for _, u := range []Unplaced{
		{Ticket: "XY-4850", Repo: "acme/web", Epic: "XY-1", By: "ann"},
		{Ticket: "XY-4847", Repo: "acme/web", Epic: "XY-1", By: "ann"},
		{Ticket: "XY-4850", Repo: "acme/globex-web", Epic: "XY-1", By: "bob"},
	} {
		if err := s.KeepUnplaced(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListUnplaced(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Ticket != "XY-4847" || got[1].Ticket != "XY-4850" || got[1].Repo != "acme/globex-web" || got[1].By != "bob" ||
		got[1].CreatedAt.IsZero() {
		t.Fatalf("unplaced = %+v; want XY-4847 then XY-4850, the newer repo kept", got)
	}
	if err := s.ClearUnplaced(ctx, []string{"XY-4850", "DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ListUnplaced(ctx); err != nil || len(got) != 1 || got[0].Ticket != "XY-4847" {
		t.Errorf("after placing XY-4850: %+v, %v; want XY-4847 alone", got, err)
	}
	if err := s.KeepUnplaced(ctx, Unplaced{Ticket: " ", Repo: "acme/web"}); err == nil {
		t.Error("an unplaced ticket with no key was kept")
	}
}
