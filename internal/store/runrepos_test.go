package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// twoRepoRun is a run whose first repo is o/api and second o/web.
func twoRepoRun(t *testing.T, s *Store, state string) Run {
	t.Helper()
	ctx := context.Background()
	r, err := s.CreateRun(ctx, Run{Epic: "E", StartedBy: "naresh", State: state, Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunRepos(ctx, r.ID, []RunRepo{
		{Repo: "o/api", Dir: "/src/api", Remote: "origin", Base: "main", Worktrees: "/wt/api"},
		{Repo: "o/web", Dir: "/src/web", Remote: "upstream", Base: "develop", Worktrees: "/wt/web"},
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRunReposStoresAndReadsEveryRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoRun(t, s, RunRunning)
	got, err := s.RunRepos(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []RunRepo{
		{Repo: "o/api", Dir: "/src/api", Remote: "origin", Base: "main", Worktrees: "/wt/api"},
		{Repo: "o/web", Dir: "/src/web", Remote: "upstream", Base: "develop", Worktrees: "/wt/web"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("RunRepos = %+v, want %+v", got, want)
	}
	// Setting again replaces the list.
	if err := s.SetRunRepos(ctx, r.ID, want[1:]); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RunRepos(ctx, r.ID); !slices.Equal(got, want[1:]) {
		t.Fatalf("RunRepos after replacing = %+v, want %+v", got, want[1:])
	}
}

func TestRunReposOfARunNeverSetIsItsOneRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := newRepoRun(t, s, "o/afm")
	if err := s.SetRunBase(ctx, r.ID, "main"); err != nil {
		t.Fatal(err)
	}
	got, err := s.RunRepos(ctx, r.ID)
	if err != nil || !slices.Equal(got, []RunRepo{{Repo: "o/afm", Base: "main"}}) {
		t.Fatalf("RunRepos = %+v, %v; want the run's one repo", got, err)
	}
	none := newRepoRun(t, s, "")
	if got, err := s.RunRepos(ctx, none.ID); err != nil || len(got) != 0 {
		t.Fatalf("RunRepos of a run with no repo = %+v, %v; want none", got, err)
	}
	if _, err := s.RunRepos(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RunRepos of an unknown run: err = %v, want ErrNotFound", err)
	}
}

func TestSetRunReposRefusesABadList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoRun(t, s, RunRunning)
	for name, list := range map[string][]RunRepo{
		"empty":      nil,
		"no repo":    {{Repo: "o/api"}, {Dir: "/src"}},
		"same twice": {{Repo: "o/api"}, {Repo: "O/API"}},
	} {
		if err := s.SetRunRepos(ctx, r.ID, list); err == nil {
			t.Errorf("%s: SetRunRepos = nil, want an error", name)
		}
	}
	if got, _ := s.RunRepos(ctx, r.ID); len(got) != 2 {
		t.Errorf("RunRepos after refused sets = %+v, want the two kept", got)
	}
	if err := s.SetRunRepos(ctx, 999, []RunRepo{{Repo: "o/api"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRunRepos on an unknown run: err = %v, want ErrNotFound", err)
	}
}

func TestSaveTicketKeepsItsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	r := twoRepoRun(t, s, RunRunning)
	save := func(tk Ticket) {
		t.Helper()
		tk.RunID = r.ID
		if err := s.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	repoOf := func(key string) string {
		t.Helper()
		got, err := s.GetTicket(ctx, r.ID, key)
		if err != nil {
			t.Fatal(err)
		}
		return got.Repo
	}
	save(Ticket{Key: "DEV-1", State: "queued"})
	if got := repoOf("DEV-1"); got != "o/api" {
		t.Errorf("a ticket saved with no repo has %q, want the run's o/api", got)
	}
	save(Ticket{Key: "DEV-2", State: "queued", Repo: "o/web"})
	save(Ticket{Key: "DEV-2", State: "building"})
	if got := repoOf("DEV-2"); got != "o/web" {
		t.Errorf("a ticket saved again with no repo has %q, want its o/web", got)
	}
	list, err := s.ListTickets(ctx, r.ID)
	if err != nil || len(list) != 2 || list[1].Repo != "o/web" {
		t.Errorf("ListTickets = %+v, %v; want DEV-2 in o/web", list, err)
	}
}

// webTicketHeld saves DEV-2 in a two-repo run as built in o/web.
func webTicketHeld(t *testing.T, s *Store, run Run, state string) {
	t.Helper()
	if err := s.SaveTicket(context.Background(), Ticket{RunID: run.ID, Key: "DEV-2", State: state, Repo: "o/web"}); err != nil {
		t.Fatal(err)
	}
}

func TestTicketRetriedMatchesOnTheTicketsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	both := twoRepoRun(t, s, RunStopped)
	webTicketHeld(t, s, both, "stalled")
	if err := s.MarkTicketRetried(ctx, both.ID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	web, api := newRepoRun(t, s, "o/web"), newRepoRun(t, s, "o/api")
	samePlan(t, s, web, both)
	samePlan(t, s, api, both)
	got, err := s.TicketRetried(ctx, web.ID, "DEV-2")
	if err != nil || !got {
		t.Errorf("TicketRetried in a later o/web run = %v, %v; want true", got, err)
	}
	if got, _ := s.TicketRetried(ctx, api.ID, "DEV-2"); got {
		t.Error("TicketRetried in a later o/api run = true, want false: DEV-2 was retried in o/web")
	}
}

func TestTakeResumeMatchesOnTheTicketsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	both := twoRepoRun(t, s, RunStopped)
	webTicketHeld(t, s, both, "held")
	if _, err := s.RequestResume(ctx, Resume{RunID: both.ID, TicketKey: "DEV-2", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	api, web := newRepoRun(t, s, "o/api"), newRepoRun(t, s, "o/web")
	if _, err := s.TakeResume(ctx, api.ID, "DEV-2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TakeResume in an o/api run: err = %v, want ErrNotFound", err)
	}
	got, err := s.TakeResume(ctx, web.ID, "DEV-2")
	if err != nil || got.TakenBy != web.ID {
		t.Errorf("TakeResume in an o/web run = %+v, %v; want it taken", got, err)
	}
}

func TestLeaseCarryMatchesOnTheTicketsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	a := carryRun(t, s, "o/api")
	if err := s.SetRunRepos(ctx, a.ID, []RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	migrationTo(t, s, a.ID, "DEV-2", "22")
	webTicketHeld(t, s, a, "held")
	if _, err := s.ReleaseTicketLeases(ctx, a.ID, "DEV-2", "ticket left building"); err != nil {
		t.Fatal(err)
	}
	api := carryRun(t, s, "o/api")
	if got, err := s.GrantProducedLeases(ctx, api.ID, "DEV-2"); err != nil || len(got) != 0 {
		t.Errorf("GrantProducedLeases in an o/api run = %+v, %v; want nothing carried", got, err)
	}
	web := carryRun(t, s, "o/web")
	if got, err := s.GrantProducedLeases(ctx, web.ID, "DEV-2"); err != nil || len(got) != 1 || got[0].CarriedRun != a.ID {
		t.Errorf("GrantProducedLeases in an o/web run = %+v, %v; want the lease carried from run %d", got, err, a.ID)
	}
}

func TestPersonDecisionsMatchOnTheTicketsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	both := twoRepoRun(t, s, RunStopped)
	if err := s.SaveTicket(ctx, Ticket{RunID: both.ID, Key: "DEV-137", State: "held", Repo: "o/web"}); err != nil {
		t.Fatal(err)
	}
	d := fileTestDecision(t, s, both.ID, "DEV-137")
	api, web := newRepoRun(t, s, "o/api"), newRepoRun(t, s, "o/web")
	if got, err := s.RepoOpenPersonDecisions(ctx, api.ID); err != nil || len(got) != 0 {
		t.Errorf("RepoOpenPersonDecisions for o/api = %+v, %v; want none", got, err)
	}
	if got, err := s.RepoOpenPersonDecisions(ctx, web.ID); err != nil || len(got) != 1 || got[0].ID != d.ID {
		t.Errorf("RepoOpenPersonDecisions for o/web = %+v, %v; want decision %d", got, err, d.ID)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RepoUnappliedPersonDecisions(ctx, api.ID); len(got) != 0 {
		t.Errorf("RepoUnappliedPersonDecisions for o/api = %+v, want none", got)
	}
	if got, _ := s.RepoUnappliedPersonDecisions(ctx, web.ID); len(got) != 1 {
		t.Errorf("RepoUnappliedPersonDecisions for o/web = %+v, want the one", got)
	}
	// A run holding both repos sees it too.
	if got, _ := s.RepoUnappliedPersonDecisions(ctx, twoRepoRun(t, s, RunRunning).ID); len(got) != 1 {
		t.Errorf("RepoUnappliedPersonDecisions for a two-repo run = %+v, want the one", got)
	}
}

func TestPlanLookupFindsARunHoldingTheRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	planned := twoRepoRun(t, s, RunPlanned)
	for _, repo := range []string{"o/api", "o/web"} {
		if got, err := s.LatestPlannedRun(ctx, "E", repo); err != nil || got.ID != planned.ID {
			t.Errorf("LatestPlannedRun(%s) = %d, %v; want run %d", repo, got.ID, err, planned.ID)
		}
		if got, err := s.LatestShownRun(ctx, "E", repo); err != nil || got.ID != planned.ID {
			t.Errorf("LatestShownRun(%s) = %d, %v; want run %d", repo, got.ID, err, planned.ID)
		}
	}
	if _, err := s.LatestPlannedRun(ctx, "E", "o/other"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LatestPlannedRun(o/other): err = %v, want ErrNotFound", err)
	}
	older, err := s.CreateRun(ctx, Run{Epic: "E", State: RunStopped, Repo: "o/web"})
	if err != nil {
		t.Fatal(err)
	}
	// A later run that holds o/web among its repos took the place of a
	// one-repo o/web run's plan.
	later := twoRepoRun(t, s, RunPlanned)
	if err := s.SavePlan(ctx, later.ID, "{}"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LaterPlan(ctx, older); err != nil || got.ID != later.ID {
		t.Errorf("LaterPlan = %d, %v; want run %d", got.ID, err, later.ID)
	}
}

// TestOneRepoStoreMigratesUnchanged builds a store at the schema before
// run repos, with a run and a retried ticket, and checks it reads back and
// matches across runs as it did.
func TestOneRepoStoreMigratesUnchanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := storeBeforeRunRepos(t)
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	r, err := s.GetRun(ctx, 1)
	if err != nil || r.Repo != "o/afm" || r.Base != "main" {
		t.Fatalf("GetRun = %+v, %v; want o/afm on main", r, err)
	}
	if got, err := s.RunRepos(ctx, 1); err != nil || !slices.Equal(got, []RunRepo{{Repo: "o/afm", Base: "main"}}) {
		t.Errorf("RunRepos = %+v, %v; want the one repo", got, err)
	}
	if tk, err := s.GetTicket(ctx, 1, "DEV-1"); err != nil || tk.Repo != "o/afm" {
		t.Errorf("GetTicket = %+v, %v; want its repo set to o/afm", tk, err)
	}
	later := newRepoRun(t, s, "o/afm")
	samePlan(t, s, later, r)
	if got, err := s.TicketRetried(ctx, later.ID, "DEV-1"); err != nil || !got {
		t.Errorf("TicketRetried in a later run of the plan = %v, %v; want true", got, err)
	}
}

// storeBeforeRunRepos writes a store at the schema before run repos, with
// run 1 in o/afm on main and its ticket DEV-1 retried, and returns its path.
func storeBeforeRunRepos(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	before := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "CREATE TABLE run_repos") })
	if before < 0 {
		t.Fatal("no migration adds run_repos")
	}
	for i := range before {
		if _, err := db.ExecContext(ctx, migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = ` + strconv.Itoa(before),
		`INSERT INTO runs (id, epic, started_by, state, started_at, repo, base) VALUES (1, 'E', 'n', 'stopped', '2026-11-01T00:00:00Z', 'o/afm', 'main')`,
		`INSERT INTO tickets (run_id, key, state, branch, pr, attempts, updated_at, started_at, retried_at)
		 VALUES (1, 'DEV-1', 'stalled', '', 0, 1, '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}
