package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// twoRepoConfigRun is a run over o/r and o/web, each with a config surface:
// o/r's owned by the DB agent and held by DEV-48, o/web's the architect's.
// DEV-48 is built in o/r and DEV-49 in o/web.
func twoRepoConfigRun(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, r := openStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetRunRepos(ctx, r.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/web"}}))
	must(st.SaveSurface(ctx, store.Surface{RunID: r.ID, Repo: "o/r", Name: "config", Paths: []string{"config/"}, Owner: hub.RoleDB}))
	must(st.SaveSurface(ctx, store.Surface{RunID: r.ID, Repo: "o/web", Name: "config", Paths: []string{"config/"}}))
	must(st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-48", Repo: "o/r", State: "building"}))
	must(st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-49", Repo: "o/web", State: "building"}))
	held, err := st.RequestLease(ctx, store.Lease{RunID: r.ID, Surface: "config", TicketKey: "DEV-48"})
	must(err)
	must(st.SetLeaseState(ctx, r.ID, held.ID, store.LeaseGranted, "plan"))
	return st, r.ID
}

// In a run of two repos, the DB agent's claim events name the surface
// repo:name, as the timeline shows them.
func TestDBAgentEventsNameTheSurfacesRepoInARunOfSeveral(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := twoRepoConfigRun(t)
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Repo: "o/web", Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB}); err != nil {
		t.Fatal(err)
	}
	c := migrationClaim(t, st, runID, "DEV-49")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", fmt.Sprintf(`{"request":%d,"yes":true,"reason":"free","migration":"0001"}`, c.Lease.ID)}}, "Reason: free."
	}}
	if _, err := newDB(t, st, runID, rt).DecideClaim(ctx, c); err != nil {
		t.Fatal(err)
	}
	evs := dbEvents(t, st, runID, "DEV-49")
	if len(evs) != 2 {
		t.Fatalf("events = %+v, want asked and granted", evs)
	}
	for _, e := range evs {
		if !strings.Contains(e.Body, `"surface":"o/web:migrations"`) {
			t.Errorf("%s event body = %s, want surface o/web:migrations", e.Kind, e.Body)
		}
	}
}

// The DB agent reads the migration ids of the claim's own repo, in that
// repo: o/r's 0007 is no bar to o/web, whose migrations are its own.
func TestDBAgentReadsMigrationIDsPerRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := twoRepoConfigRun(t)
	for _, repo := range []string{"o/r", "o/web"} {
		if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Repo: repo, Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := st.RequestLease(ctx, store.Lease{RunID: runID, Repo: "o/r", Surface: "migrations", TicketKey: "DEV-48"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantMigration(ctx, runID, l.ID, "0007_r_only", "free"); err != nil {
		t.Fatal(err)
	}
	c := migrationClaim(t, st, runID, "DEV-49")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", fmt.Sprintf(`{"request":%d,"yes":true,"reason":"free","migration":"0001"}`, c.Lease.ID)}}, "Reason: free."
	}}
	d, err := NewDB(rt, st, DBConfig{RunID: runID, Dir: "/r", RepoDirs: map[string]string{"o/r": "/r", "o/web": "/web"}, Args: []string{"--x"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DecideClaim(ctx, c); err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) == 0 {
		t.Fatal("no DB agent turn")
	}
	req := rt.reqs[0]
	if strings.Contains(req.Prompt, "0007_r_only") {
		t.Errorf("o/web's claim prompt names o/r's migration id:\n%s", req.Prompt)
	}
	if req.Dir != "/web" {
		t.Errorf("turn ran in %q, want o/web's clone", req.Dir)
	}
}

// A claim on o/web's architect-owned config is put to the architect, not
// refused for o/r's DB-owned config, and o/r's holder is not its holder.
func TestArchitectDecidesAClaimOnItsOwnRepoSurface(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := twoRepoConfigRun(t)
	cl := claimOn(t, st, runID, "config")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", fmt.Sprintf(`{"request":%d,"yes":true,"reason":"free"}`, cl.Lease.ID)}}, "Reason: free"
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideClaim(ctx, cl)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingGranted || ru.ByConductor {
		t.Errorf("ruling = %+v, want granted by the architect", ru)
	}
	if len(rt.reqs) == 0 || strings.Contains(rt.reqs[0].Prompt, "DEV-48 holds") {
		t.Errorf("turns = %d; want a turn whose prompt does not name o/r's holder for o/web's config", len(rt.reqs))
	}
}

// Two repos each with a migrations surface: a producer in each repo builds
// at the same time as the other, and two producers in one repo do not.
func TestConflictSetsAreKeptPerRepo(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Repo: "o/api", Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB},
		{Repo: "o/web", Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB},
	}
	tickets := []Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "A-2", Repo: "o/web", Produces: []string{"migrations"}},
		{Key: "A-3", Repo: "o/api", Produces: []string{"migrations"}},
	}
	p := Derive(surfaces, tickets, nil)
	if p.Conflicts("A-1", "A-2") {
		t.Error("A-1 (o/api) and A-2 (o/web) conflict, want them free to build at once")
	}
	if !p.Conflicts("A-1", "A-3") {
		t.Error("A-1 and A-3, both producing o/api's migrations, do not conflict")
	}
	if s, _ := p.Shared("A-1", "A-3"); s != "o/api:migrations" {
		t.Errorf("Shared(A-1, A-3) = %q, want o/api:migrations", s)
	}
	want := []ConflictSet{{Repo: "o/api", Surface: "migrations", Tickets: []string{"A-1", "A-3"}}}
	if len(p.ConflictSets) != 1 || p.ConflictSets[0].Repo != want[0].Repo || !slices.Equal(p.ConflictSets[0].Tickets, want[0].Tickets) {
		t.Errorf("ConflictSets = %+v, want %+v", p.ConflictSets, want)
	}
}

// A surface the map gives no repo is one surface, whichever repo its
// producers are in, so they never build at the same time.
func TestASurfaceWithNoRepoIsOneSurfaceForEveryRepo(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB}}
	tickets := []Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "W-1", Repo: "o/web", Produces: []string{"migrations"}},
	}
	if p := Derive(surfaces, tickets, nil); !p.Conflicts("A-1", "W-1") {
		t.Errorf("A-1 and W-1 produce the one migrations surface but do not conflict: %+v", p.ConflictSets)
	}
}

// The planner puts a surface the map gives no repo in the run's own repo,
// as the store does, so the plan shows it as repo:name and its producers
// in two repos share a conflict set; the store then grants the first and
// holds the second.
func TestPlannerPutsASurfaceWithNoRepoInTheRunsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	if err := st.SetRunRepos(ctx, r.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gitRepo(t, dir)
	if _, err := WriteSurfaceMap(dir, SurfaceMap{Tickets: []string{"A-1", "W-1"}, Surfaces: []Surface{{Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB}}}); err != nil {
		t.Fatal(err)
	}
	produces := `{"choices": {"surface:migrations": "produces", "size": "S"}, "files": {"surface:migrations": ["db/0002.sql"]}, "reason": "r"}`
	rt := &fakeRunner{replies: []string{produces, produces}}
	pl, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: dir, GitHubRepo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := pl.Plan(ctx, []Ticket{{Key: "A-1", Repo: "o/r"}, {Key: "W-1", Repo: "o/web"}})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(p.Surfaces) != 1 || p.Surfaces[0].Repo != "o/r" {
		t.Errorf("plan surfaces = %+v, want migrations in o/r", p.Surfaces)
	}
	if s, ok := p.Shared("A-1", "W-1"); !ok || s != "o/r:migrations" {
		t.Errorf("Shared(A-1, W-1) = %q, %v; want o/r:migrations", s, ok)
	}
	for _, key := range []string{"A-1", "W-1"} {
		if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: key, Repo: map[string]string{"A-1": "o/r", "W-1": "o/web"}[key], State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GrantProducedLeases(ctx, r.ID, "A-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantProducedLeases(ctx, r.ID, "W-1"); !errors.Is(err, store.ErrLeaseHeld) {
		t.Errorf("GrantProducedLeases(W-1) = %v, want ErrLeaseHeld: it is the one surface A-1 holds", err)
	}
}

// A consumer waits on the contract of its own repo's surface, or the one
// repo's that has it, named repo:name in a plan of several repos.
func TestWaitsForContractsNameTheRepoInARunOfSeveral(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Repo: "o/api", Name: "invoice-api", Paths: []string{"api/"}}}
	tickets := []Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"invoice-api"}},
		{Key: "W-1", Repo: "o/web", Consumes: []string{"invoice-api"}},
	}
	p := Derive(surfaces, tickets, nil)
	w, _ := p.Ticket("W-1")
	if !slices.Equal(w.WaitsForContracts, []string{"o/api:invoice-api"}) {
		t.Errorf("W-1 waits for %v, want o/api:invoice-api", w.WaitsForContracts)
	}
	frozen := Derive(surfaces, tickets, map[string]bool{"o/api:invoice-api": true})
	if w, _ := frozen.Ticket("W-1"); !w.Ready() {
		t.Errorf("W-1 with the contract frozen waits for %v, want it ready", w.WaitsForContracts)
	}
}

// A plan of one repo shows and keys its surfaces by name alone, as before.
func TestOneRepoPlanKeepsNamesAlone(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{{Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB}}
	tickets := []Ticket{
		{Key: "A-1", Repo: "o/afm", Produces: []string{"migrations"}},
		{Key: "A-2", Produces: []string{"migrations"}},
	}
	p := Derive(surfaces, tickets, nil)
	if s, ok := p.Shared("A-1", "A-2"); !ok || s != "migrations" {
		t.Errorf("Shared = %q, %v; want migrations", s, ok)
	}
	if p.MultiRepo() {
		t.Error("MultiRepo of a one-repo plan = true")
	}
}

func TestFormatShowsRepoAndNameInARunOfSeveral(t *testing.T) {
	t.Parallel()
	surfaces := []Surface{
		{Repo: "o/api", Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB},
		{Repo: "o/web", Name: "migrations", Paths: []string{"db/"}, Owner: hub.RoleDB},
	}
	tickets := []Ticket{
		{Key: "A-1", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "A-3", Repo: "o/api", Produces: []string{"migrations"}},
		{Key: "A-2", Repo: "o/web", Produces: []string{"migrations"}},
	}
	out := Format(store.Run{ID: 1, Epic: "E"}, Derive(surfaces, tickets, nil), store.Plan{}, nil)
	for _, want := range []string{"  o/api:migrations: db/", "  o/web:migrations: db/", "  o/api:migrations: A-1, A-3"} {
		if !strings.Contains(out, want) {
			t.Errorf("Format does not show %q:\n%s", want, out)
		}
	}
}
