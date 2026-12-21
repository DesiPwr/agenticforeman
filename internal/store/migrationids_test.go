package store

import (
	"context"
	"errors"
	"testing"
)

func migrationRun(t *testing.T) (*Store, int64, Lease, Lease) {
	t.Helper()
	ctx := context.Background()
	st, _ := openTest(t)
	r, err := st.CreateRun(ctx, Run{Epic: "E", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSurface(ctx, Surface{RunID: r.ID, Name: "db.migrations", Paths: []string{"db/**"}, Owner: "db", Additive: true}); err != nil {
		t.Fatal(err)
	}
	var ls []Lease
	for _, k := range []string{"DEV-1", "DEV-2"} {
		l, err := st.RequestLease(ctx, Lease{RunID: r.ID, Surface: "db.migrations", TicketKey: k})
		if err != nil {
			t.Fatal(err)
		}
		ls = append(ls, l)
	}
	return st, r.ID, ls[0], ls[1]
}

func TestGrantMigrationGivesEachIDToOneTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID, a, b := migrationRun(t)
	if err := st.GrantMigration(ctx, runID, a.ID, "0042", "free"); err != nil {
		t.Fatalf("GrantMigration: %v", err)
	}
	err := st.GrantMigration(ctx, runID, b.ID, "0042", "free")
	if !errors.Is(err, ErrMigrationTaken) {
		t.Fatalf("second GrantMigration of 0042 = %v, want ErrMigrationTaken", err)
	}
	leases, err := st.ListLeases(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if leases[0].State != LeaseGranted || leases[0].Reason != "free" || leases[1].State != LeaseRequested {
		t.Errorf("leases = %+v, want the first granted and the second still requested", leases)
	}
	if err := st.GrantMigration(ctx, runID, b.ID, "0043", "next"); err != nil {
		t.Fatalf("GrantMigration 0043: %v", err)
	}
	ms, err := st.ListMigrations(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].ID != "0042" || ms[0].TicketKey != "DEV-1" || ms[0].LeaseID != a.ID ||
		ms[1].ID != "0043" || ms[1].TicketKey != "DEV-2" || ms[1].CreatedAt.IsZero() {
		t.Errorf("migrations = %+v, want 0042 for DEV-1 then 0043 for DEV-2", ms)
	}
}

func TestGrantMigrationRefusesWhatItCannotGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID, a, _ := migrationRun(t)
	if err := st.GrantMigration(ctx, runID, a.ID, "", "free"); err == nil {
		t.Error("an empty migration id was granted")
	}
	if err := st.GrantMigration(ctx, runID, 999, "0042", "free"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown lease = %v, want ErrNotFound", err)
	}
	if err := st.SetLeaseState(ctx, runID, a.ID, LeaseRefused, "no"); err != nil {
		t.Fatal(err)
	}
	if err := st.GrantMigration(ctx, runID, a.ID, "0042", "free"); err == nil {
		t.Error("a refused lease was granted")
	}
	if ms, _ := st.ListMigrations(ctx, runID); len(ms) != 0 {
		t.Errorf("migrations = %+v, want none given", ms)
	}
}
