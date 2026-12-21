package hub

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// repoRun opens a run of repo o/r with the fixture's surfaces.
func repoRun(t *testing.T, st *store.Store) store.Run {
	t.Helper()
	ctx := context.Background()
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "naresh", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, store.Surface{RunID: run.ID, Name: "migrations", Paths: []string{"db/"}, Owner: RoleDB}); err != nil {
		t.Fatal(err)
	}
	return run
}

// The DB agent once refused a ticket by naming a request granted in an
// earlier run. A ruling may name only a grant open in the run, or the request it
// decides.
func TestGrantNamesOnlyAGrantOpenInTheRun(t *testing.T) {
	ctx := context.Background()
	st := newFixture(t).st
	a := repoRun(t, st)
	old, err := st.RequestLease(ctx, store.Lease{RunID: a.ID, Surface: "migrations", TicketKey: "DEV-127"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantMigration(ctx, a.ID, old.ID, "22", "next free id"); err != nil {
		t.Fatal(err)
	}
	b := repoRun(t, st)
	open, err := st.RequestLease(ctx, store.Lease{RunID: b.ID, Surface: "migrations", TicketKey: "DEV-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantMigration(ctx, b.ID, open.ID, "23", "next free id"); err != nil {
		t.Fatal(err)
	}
	ask, err := st.RequestLease(ctx, store.Lease{RunID: b.ID, Surface: "migrations", TicketKey: "DEV-127"})
	if err != nil {
		t.Fatal(err)
	}
	db, err := New(st, Identity{RunID: b.ID, Role: RoleDB, Agent: "db"})
	if err != nil {
		t.Fatal(err)
	}
	grantCall := func(reason string) string {
		return fmt.Sprintf(`{"request":%d,"yes":false,"reason":%q}`, ask.ID, reason)
	}
	callFails(t, db, "grant", grantCall(fmt.Sprintf("DEV-127 already holds migration 22 under request %d", old.ID)),
		fmt.Sprintf("request %d", old.ID))
	callFails(t, db, "grant", grantCall(fmt.Sprintf("see lease %d", old.ID)), fmt.Sprintf("request %d", old.ID))
	leases, err := st.ListLeases(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := leases[len(leases)-1]; got.ID != ask.ID || got.State != store.LeaseRequested {
		t.Errorf("request after a refused ruling = %+v, want it still requested", got)
	}
	call(t, db, "grant", grantCall(fmt.Sprintf("request %d: wait for DEV-2's request %d to be released", ask.ID, open.ID)))
}

// TestARetriedTicketEditsUnderTheLeaseItHeldInTheLastRun replays a real case:
// it held a migration lease in one run, was held, and was retried in the next,
// where merging main needed edits inside the migrations surface.
func TestARetriedTicketEditsUnderTheLeaseItHeldInTheLastRun(t *testing.T) {
	ctx := context.Background()
	st := newFixture(t).st
	a := repoRun(t, st)
	l, err := st.RequestLease(ctx, store.Lease{RunID: a.ID, Surface: "migrations", TicketKey: "DEV-127"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantMigration(ctx, a.ID, l.ID, "22", "next free id"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: a.ID, Key: "DEV-127", State: "held"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReleaseTicketLeases(ctx, a.ID, "DEV-127", "ticket left building"); err != nil {
		t.Fatal(err)
	}

	b := repoRun(t, st)
	if err := st.SaveTicket(ctx, store.Ticket{RunID: b.ID, Key: "DEV-127", State: "building"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantProducedLeases(ctx, b.ID, "DEV-127"); err != nil {
		t.Fatal(err)
	}
	s, err := New(st, Identity{RunID: b.ID, Role: RoleBuilder, Agent: "builder-DEV-127", Ticket: "DEV-127"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if out := editor(t, s, root)("Edit", "file_path", filepath.Join(root, "db", "022_kind.sql")); out != nil {
		t.Errorf("edit of the migration in run B with no new claim = %v, want it allowed", out)
	}
	ms, err := st.ListMigrations(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].ID != "22" || ms[0].TicketKey != "DEV-127" {
		t.Errorf("migration ids in run B = %+v, want 22 for DEV-127", ms)
	}
}
