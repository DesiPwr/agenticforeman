package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

// twoRepoMigrations is a two-repo run where o/api and o/web each have a
// migrations surface owned by the DB agent, DEV-1 built in o/api and DEV-2
// in o/web.
func twoRepoMigrations(t *testing.T, s *Store) Run {
	t.Helper()
	ctx := context.Background()
	r := twoRepoRun(t, s, RunRunning)
	for _, repo := range []string{"o/api", "o/web"} {
		if err := s.SaveSurface(ctx, Surface{RunID: r.ID, Repo: repo, Name: "migrations", Paths: []string{"db/"}, Owner: "db"}); err != nil {
			t.Fatalf("SaveSurface(%s:migrations): %v", repo, err)
		}
	}
	for key, repo := range map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"} {
		if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: key, Repo: repo, State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// grantMigrationTo has key claim migrations and be granted id.
func grantMigrationTo(t *testing.T, s *Store, runID int64, key, id string) {
	t.Helper()
	ctx := context.Background()
	l, err := s.RequestLease(ctx, Lease{RunID: runID, Surface: "migrations", TicketKey: key})
	if err != nil {
		t.Fatalf("RequestLease(%s): %v", key, err)
	}
	if err := s.GrantMigration(ctx, runID, l.ID, id, "ok"); err != nil {
		t.Fatalf("GrantMigration(%s, %s): %v", key, id, err)
	}
}

func TestTwoReposEachWithAMigrationsSurfaceHoldLeasesAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoMigrations(t, s)

	surfaces, err := s.ListSurfaces(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(surfaces) != 2 || surfaces[0].Repo != "o/api" || surfaces[1].Repo != "o/web" {
		t.Fatalf("ListSurfaces = %+v, want o/api:migrations and o/web:migrations", surfaces)
	}

	// Each ticket claims "migrations" by name; the lease is on its own repo's.
	// One migration id in each repo: the ids are kept per repo.
	for _, key := range []string{"DEV-1", "DEV-2"} {
		grantMigrationTo(t, s, r.ID, key, "0042")
	}
	leases, err := s.ListLeases(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, l := range leases {
		if l.State != LeaseGranted {
			t.Errorf("lease %+v is %s, want granted", l, l.State)
		}
		got[l.TicketKey] = l.Repo
	}
	if want := map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("lease repos = %v, want %v", got, want)
	}
	migs, err := s.ListMigrations(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(migs) != 2 || migs[0].Repo == migs[1].Repo {
		t.Errorf("ListMigrations = %+v, want 0042 once in each repo", migs)
	}

	// A third ticket in o/api asking for 0042 again is refused: one repo,
	// one id.
	if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-3", Repo: "o/api", State: "building"}); err != nil {
		t.Fatal(err)
	}
	l, err := s.RequestLease(ctx, Lease{RunID: r.ID, Surface: "migrations", TicketKey: "DEV-3"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.GrantMigration(ctx, r.ID, l.ID, "0042", "again"); !errors.Is(err, ErrMigrationTaken) {
		t.Errorf("GrantMigration of 0042 again in o/api = %v, want ErrMigrationTaken", err)
	}
}

// The plan's grants of a surface allowing one holder are per repo too.
func TestPlanGrantsOneHolderSurfacesPerRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoMigrations(t, s)
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if err := s.LinkTicketSurface(ctx, TicketSurface{RunID: r.ID, TicketKey: key, Surface: "migrations", Relation: RelProduces}); err != nil {
			t.Fatalf("LinkTicketSurface(%s): %v", key, err)
		}
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		got, err := s.GrantProducedLeases(ctx, r.ID, key)
		if err != nil {
			t.Fatalf("GrantProducedLeases(%s): %v", key, err)
		}
		if len(got) != 1 || got[0].Surface != "migrations" {
			t.Errorf("GrantProducedLeases(%s) = %+v, want its repo's migrations", key, got)
		}
	}
	// A second o/api producer waits for DEV-1.
	if err := s.SaveTicket(ctx, Ticket{RunID: r.ID, Key: "DEV-3", Repo: "o/api", State: "building"}); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkTicketSurface(ctx, TicketSurface{RunID: r.ID, TicketKey: "DEV-3", Surface: "migrations", Relation: RelProduces}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GrantProducedLeases(ctx, r.ID, "DEV-3"); !errors.Is(err, ErrLeaseHeld) {
		t.Errorf("GrantProducedLeases(DEV-3) = %v, want ErrLeaseHeld: DEV-1 holds o/api:migrations", err)
	}
}

// Contracts of two repos' same-named surfaces are kept apart, and a bare
// name that more than one repo has is refused rather than guessed.
func TestContractsArePerRepoSurface(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoMigrations(t, s)
	if _, err := s.ProposeContract(ctx, r.ID, "migrations", "a", "v1"); err == nil {
		t.Error("ProposeContract on a name two repos have succeeded, want it refused as ambiguous")
	}
	api, err := s.ProposeContract(ctx, r.ID, SurfaceRef("o/api", "migrations"), "a", "api v1")
	if err != nil {
		t.Fatal(err)
	}
	if api.Repo != "o/api" || api.Surface != "migrations" || api.Version != 1 {
		t.Errorf("ProposeContract(o/api:migrations) = %+v", api)
	}
	web, err := s.ProposeContract(ctx, r.ID, SurfaceRef("o/web", "migrations"), "a", "web v1")
	if err != nil {
		t.Fatal(err)
	}
	if web.Version != 1 {
		t.Errorf("o/web:migrations version = %d, want 1: its own contract", web.Version)
	}
	if err := s.FreezeContract(ctx, r.ID, SurfaceRef("o/web", "migrations"), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FrozenContract(ctx, r.ID, SurfaceRef("o/api", "migrations")); !errors.Is(err, ErrNotFound) {
		t.Errorf("FrozenContract(o/api:migrations) = %v, want ErrNotFound: only o/web's is frozen", err)
	}
	cv, err := s.FrozenContract(ctx, r.ID, SurfaceRef("o/web", "migrations"))
	if err != nil || cv.Body != "web v1" {
		t.Errorf("FrozenContract(o/web:migrations) = %+v, %v", cv, err)
	}
}

// A web ticket consuming the backend's API, which only o/api has, links to
// it by name, and waits on it shown as repo:name.
func TestAConsumerInAnotherRepoWaitsOnTheSurfaceShownWithItsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoMigrations(t, s)
	if err := s.SaveSurface(ctx, Surface{RunID: r.ID, Repo: "o/api", Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []TicketSurface{
		{RunID: r.ID, TicketKey: "DEV-1", Surface: "invoice-api", Relation: RelProduces},
		{RunID: r.ID, TicketKey: "DEV-2", Surface: "invoice-api", Relation: RelConsumes},
		{RunID: r.ID, TicketKey: "DEV-1", Surface: "migrations", Relation: RelProduces},
		{RunID: r.ID, TicketKey: "DEV-2", Surface: "migrations", Relation: RelConsumes},
	} {
		if err := s.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatalf("LinkTicketSurface(%+v): %v", ts, err)
		}
	}
	got, err := s.UnfrozenConsumed(ctx, r.ID, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	// DEV-2 consumes its own repo's migrations, which nobody produces, so it
	// waits only for o/api's invoice-api.
	if !slices.Equal(got, []string{"o/api:invoice-api"}) {
		t.Errorf("UnfrozenConsumed(DEV-2) = %v, want [o/api:invoice-api]", got)
	}
}

// A run of one repo names its surfaces as before: by name alone.
func TestOneRepoRunNamesSurfacesAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := newRepoRun(t, s, "o/afm")
	saveSurfaces(t, s, r.ID, "api")
	got, err := s.ListSurfaces(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Repo != "o/afm" {
		t.Fatalf("ListSurfaces = %+v, want api in o/afm", got)
	}
	if ref, err := s.ShowSurface(ctx, r.ID, got[0].Repo, got[0].Name); err != nil || ref != "api" {
		t.Errorf("ShowSurface in a one-repo run = %q, %v, want api", ref, err)
	}
	two := twoRepoRun(t, s, RunRunning)
	if ref, err := s.ShowSurface(ctx, two.ID, "o/web", "api"); err != nil || ref != "o/web:api" {
		t.Errorf("ShowSurface in a two-repo run = %q, %v, want o/web:api", ref, err)
	}
}

// storeAt opens a store migrated to version, after running rows on it
// there.
func storeAt(t *testing.T, version int, rows ...string) *Store {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations[:version] {
		if _, err := db.ExecContext(ctx, m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	for _, q := range append([]string{fmt.Sprintf("PRAGMA user_version = %d", version)}, rows...) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// A store of v0.1.42 (version 41) holding surfaces, leases, contracts,
// edges, pauses and migration ids keeps every row through migration 42,
// each in its run's only repo.
func TestMigration42PutsExistingSurfacesInTheRunsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := storeAt(t, 41,
		`INSERT INTO runs (id, repo, epic, started_by, state, started_at) VALUES (4, 'o/afm', 'DEV-1', 'ann', 'done', '2026-11-30T00:00:00Z')`,
		`INSERT INTO surfaces (run_id, name, paths, contract, owner, additive) VALUES (4, 'migrations', '["db/"]', '', 'db', 0)`,
		`INSERT INTO leases (id, run_id, surface, ticket_key, state, reason, created_at, updated_at) VALUES (9, 4, 'migrations', 'DEV-2', 'granted', 'r', '2026-11-30T00:00:00Z', '2026-11-30T00:00:00Z')`,
		`INSERT INTO migration_ids (run_id, migration, ticket_key, lease_id, created_at) VALUES (4, '0042', 'DEV-2', 9, '2026-11-30T00:00:00Z')`,
		`INSERT INTO contracts (run_id, surface, frozen_version) VALUES (4, 'migrations', 1)`,
		`INSERT INTO contract_versions (run_id, surface, version, author, body, created_at, frozen_at) VALUES (4, 'migrations', 1, 'a', 'v1', '2026-11-30T00:00:00Z', '2026-11-30T00:00:00Z')`,
		`INSERT INTO ticket_surfaces (run_id, ticket_key, surface, relation) VALUES (4, 'DEV-2', 'migrations', 'produces')`,
		`INSERT INTO messages (id, run_id, sender, recipient, kind, body, created_at) VALUES (3, 4, 'a', 'b', 'blocking', 'diff', '2026-11-30T00:00:00Z')`,
		`INSERT INTO contract_pauses (run_id, message_id, ticket_key, surface, from_version, to_version) VALUES (4, 3, 'DEV-3', 'migrations', 1, 2)`,
	)
	checkMigratedLeases(t, s)
	checkMigratedContracts(t, s)
	var bad int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&bad); err != nil || bad != 0 {
		t.Errorf("foreign key violations after migration = %d, %v", bad, err)
	}
}

// checkMigratedLeases checks run 4's surface, lease and migration id are
// in o/afm after migration 42.
func checkMigratedLeases(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	surfaces, err := s.ListSurfaces(ctx, 4)
	if err != nil || len(surfaces) != 1 || surfaces[0].Repo != "o/afm" {
		t.Errorf("surfaces after migration = %+v, %v", surfaces, err)
	}
	leases, err := s.ListLeases(ctx, 4)
	if err != nil || len(leases) != 1 || leases[0].Repo != "o/afm" || leases[0].ID != 9 {
		t.Errorf("leases after migration = %+v, %v", leases, err)
	}
	migs, err := s.ListMigrations(ctx, 4)
	if err != nil || len(migs) != 1 || migs[0].Repo != "o/afm" || migs[0].LeaseID != 9 {
		t.Errorf("migration ids after migration = %+v, %v", migs, err)
	}
}

// checkMigratedContracts checks run 4's contract, edge and pause are in
// o/afm after migration 42.
func checkMigratedContracts(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	cv, err := s.FrozenContract(ctx, 4, "migrations")
	if err != nil || cv.Repo != "o/afm" || cv.Body != "v1" {
		t.Errorf("frozen contract after migration = %+v, %v", cv, err)
	}
	producers, err := s.ProducersOf(ctx, 4, "migrations")
	if err != nil || !slices.Equal(producers, []string{"DEV-2"}) {
		t.Errorf("producers after migration = %v, %v", producers, err)
	}
	pauses, err := s.OpenPauses(ctx, 4, "DEV-3")
	if err != nil || len(pauses) != 1 || pauses[0].Repo != "o/afm" {
		t.Errorf("pauses after migration = %+v, %v", pauses, err)
	}
}
