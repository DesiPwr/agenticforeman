package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// heldRun is a run of o/afm where ticket was granted the migrations lease
// with migration id 22 and was then left in state, its lease released on
// leaving building. It returns the run and the lease.
func heldRun(t *testing.T, s *Store, ticket, state string) (Run, Lease) {
	t.Helper()
	ctx := context.Background()
	run := carryRun(t, s, "o/afm")
	l := migrationTo(t, s, run.ID, ticket, "22")
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: ticket, State: state}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReleaseTicketLeases(ctx, run.ID, ticket, "ticket left building"); err != nil {
		t.Fatal(err)
	}
	return run, l
}

func carryRun(t *testing.T, s *Store, repo string) Run {
	t.Helper()
	run := newRepoRun(t, s, repo)
	for _, sf := range []Surface{
		{RunID: run.ID, Name: "migrations", Paths: []string{"db/"}, Owner: "db"},
		{RunID: run.ID, Name: "routes", Paths: []string{"api/"}, Additive: true},
	} {
		if err := s.SaveSurface(context.Background(), sf); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

// migrationTo grants ticket the migrations lease with migration id m.
func migrationTo(t *testing.T, s *Store, runID int64, ticket, m string) Lease {
	t.Helper()
	ctx := context.Background()
	l, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: "migrations", TicketKey: ticket})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GrantMigration(ctx, runID, l.ID, m, "next free id"); err != nil {
		t.Fatal(err)
	}
	return l
}

func grantTo(t *testing.T, s *Store, runID int64, surface, ticket string) {
	t.Helper()
	ctx := context.Background()
	l, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: surface, TicketKey: ticket})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetLeaseState(ctx, runID, l.ID, LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
}

// carriedTo returns the migration ids ticket has in a run.
func carriedTo(t *testing.T, s *Store, runID int64, ticket string) []Migration {
	t.Helper()
	ms, err := s.ListMigrations(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	var out []Migration
	for _, m := range ms {
		if m.TicketKey == ticket {
			out = append(out, m)
		}
	}
	return out
}

func TestGrantProducedLeasesCarriesWhatAHeldTicketHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a, old := heldRun(t, s, "DEV-127", "held")
	b := carryRun(t, s, "o/afm")

	got, err := s.GrantProducedLeases(ctx, b.ID, "DEV-127")
	if err != nil || len(got) != 1 {
		t.Fatalf("GrantProducedLeases = %+v, %v; want the one carried lease", got, err)
	}
	l := got[0]
	if l.Surface != "migrations" || l.State != LeaseGranted || l.CarriedRun != a.ID || l.CarriedFrom != old.ID {
		t.Errorf("carried lease = %+v, want migrations granted, from run %d request %d", l, a.ID, old.ID)
	}
	for _, want := range []string{fmt.Sprintf("run %d", a.ID), fmt.Sprintf("request %d", old.ID), "migration 22"} {
		if !strings.Contains(l.Reason, want) {
			t.Errorf("reason %q does not name %q", l.Reason, want)
		}
	}
	leases, err := s.ListLeases(ctx, b.ID)
	if err != nil || len(leases) != 1 || leases[0].CarriedRun != a.ID || leases[0].CarriedFrom != old.ID {
		t.Errorf("leases in run B = %+v, %v; want the carried one as stored", leases, err)
	}
	if ms := carriedTo(t, s, b.ID, "DEV-127"); len(ms) != 1 || ms[0].ID != "22" || ms[0].LeaseID != l.ID {
		t.Errorf("migration ids in run B = %+v, want 22 under lease %d", ms, l.ID)
	}
}

// Once carried, a later start in the run carries nothing again, even after
// the carried lease is released.
func TestGrantProducedLeasesCarriesOncePerRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	heldRun(t, s, "DEV-127", "stalled")
	b := carryRun(t, s, "o/afm")
	if got, err := s.GrantProducedLeases(ctx, b.ID, "DEV-127"); err != nil || len(got) != 1 {
		t.Fatalf("GrantProducedLeases = %+v, %v; want the lease carried", got, err)
	}
	if _, err := s.ReleaseTicketLeases(ctx, b.ID, "DEV-127", "ticket left building"); err != nil {
		t.Fatal(err)
	}
	if again, err := s.GrantProducedLeases(ctx, b.ID, "DEV-127"); err != nil || len(again) != 0 {
		t.Errorf("second GrantProducedLeases = %+v, %v; want nothing carried again", again, err)
	}
}

func TestGrantProducedLeasesCarriesNothingItMayNot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		state string // the ticket's state in the earlier run
		repo  string // the later run's repo
		setup func(t *testing.T, s *Store, run Run)
	}{
		{name: "another ticket has the migration id", state: "stalled", repo: "o/afm",
			setup: func(t *testing.T, s *Store, run Run) {
				migrationTo(t, s, run.ID, "DEV-2", "22")
				if _, err := s.ReleaseTicketLeases(context.Background(), run.ID, "DEV-2", "done"); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "the ticket was done, not held", state: "done", repo: "o/afm"},
		{name: "the earlier run was another repo's", state: "held", repo: "o/other"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			heldRun(t, s, "DEV-127", c.state)
			b := carryRun(t, s, c.repo)
			if c.setup != nil {
				c.setup(t, s, b)
			}
			got, err := s.GrantProducedLeases(context.Background(), b.ID, "DEV-127")
			if err != nil || len(got) != 0 {
				t.Errorf("GrantProducedLeases = %+v, %v; want nothing carried", got, err)
			}
			if ms := carriedTo(t, s, b.ID, "DEV-127"); len(ms) != 0 {
				t.Errorf("migration ids carried to DEV-127 = %+v, want none", ms)
			}
		})
	}
}

func TestGrantProducedLeasesCarriesAnAdditiveSurfaceBesideOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a := carryRun(t, s, "o/afm")
	grantTo(t, s, a.ID, "routes", "DEV-127")
	if err := s.SaveTicket(ctx, Ticket{RunID: a.ID, Key: "DEV-127", State: "held"}); err != nil {
		t.Fatal(err)
	}
	b := carryRun(t, s, "o/afm")
	grantTo(t, s, b.ID, "routes", "DEV-2")
	got, err := s.GrantProducedLeases(ctx, b.ID, "DEV-127")
	if err != nil || len(got) != 1 || got[0].Surface != "routes" || got[0].CarriedRun != a.ID {
		t.Errorf("GrantProducedLeases = %+v, %v; want routes carried from run %d", got, err, a.ID)
	}
}
