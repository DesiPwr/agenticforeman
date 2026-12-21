package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// The run's repo was held in lowercase while its tickets
// named it as GitHub does, so no answered request about them was applied.
// A decision whose ticket's repo differs from the run's only in case is
// the run's to apply, once.
func TestAnAnsweredDecisionMatchesARepoWhateverItsCase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "")
	if err := s.SetRunRepos(ctx, run.ID, []RunRepo{{Repo: "globex-corp/globex-web"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "DEV-137", State: "held", Repo: "Globex-Corp/globex-web"}); err != nil {
		t.Fatal(err)
	}
	d := fileTestDecision(t, s, run.ID, "DEV-137")
	if got, err := s.RepoOpenPersonDecisions(ctx, run.ID); err != nil || len(got) != 1 {
		t.Errorf("RepoOpenPersonDecisions = %+v, %v; want the one", got, err)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RepoUnappliedPersonDecisions(ctx, run.ID); err != nil || len(got) != 1 || got[0].ID != d.ID {
		t.Fatalf("RepoUnappliedPersonDecisions = %+v, %v; want decision %d", got, err, d.ID)
	}
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RepoUnappliedPersonDecisions(ctx, run.ID); len(got) != 0 {
		t.Errorf("RepoUnappliedPersonDecisions once applied = %+v, want none", got)
	}
	// A later run holding the repo in another case sees the earlier run's
	// open decisions too.
	open := fileTestDecision(t, s, run.ID, "DEV-137")
	later := newRepoRun(t, s, "GLOBEX-CORP/GLOBEX-WEB")
	if _, err := s.db.ExecContext(ctx, `UPDATE runs SET repo = ? WHERE id = ?`, "GLOBEX-CORP/GLOBEX-WEB", later.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RepoOpenPersonDecisions(ctx, later.ID); err != nil || len(got) != 1 || got[0].ID != open.ID {
		t.Errorf("RepoOpenPersonDecisions for a later run = %+v, %v; want decision %d", got, err, open.ID)
	}
}

// Rows written from now on take the spelling afm already holds with
// capitals, as GitHub returns it, so a lowercase name typed later does not
// split a repo in two.
func TestARepoNameIsStoredInOneCase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	first := newRepoRun(t, s, "Org/Web")
	second := newRepoRun(t, s, "org/web")
	if second.Repo != "Org/Web" {
		t.Errorf("second run's repo = %q, want Org/Web", second.Repo)
	}
	if err := s.SetRunRepos(ctx, second.ID, []RunRepo{{Repo: "ORG/WEB"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.RunRepos(ctx, second.ID); len(got) != 1 || got[0].Repo != "Org/Web" {
		t.Errorf("run repos = %+v, want Org/Web", got)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: first.ID, Key: "DEV-1", State: "queued", Repo: "org/WEB"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTicket(ctx, first.ID, "DEV-1"); got.Repo != "Org/Web" {
		t.Errorf("ticket repo = %q, want Org/Web", got.Repo)
	}
	// A repo afm has never seen keeps the spelling it is given.
	if r := newRepoRun(t, s, "o/api"); r.Repo != "o/api" {
		t.Errorf("new repo = %q, want o/api", r.Repo)
	}
}

// The repo is stored in lowercase first. Once
// GitHub's spelling is known it is the one afm keeps: every row naming
// the repo, in any run and any table, takes it, and so does every row
// written after, whatever case it is given in.
func TestGitHubsSpellingOfARepoIsKeptEverywhere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "globex-corp/globex-web")
	if err := s.SetRunRepos(ctx, run.ID, []RunRepo{{Repo: "globex-corp/globex-web"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "XY-1", State: "held"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSurface(ctx, Surface{RunID: run.ID, Name: "db", Paths: []string{"db/"}, Owner: "XY-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestLease(ctx, Lease{RunID: run.ID, Surface: "db", TicketKey: "XY-1", Reason: "migrations"}); err != nil {
		t.Fatal(err)
	}
	const github = "Globex-Corp/globex-web"
	if err := s.SetRepoName(ctx, github); err != nil {
		t.Fatalf("SetRepoName: %v", err)
	}
	for _, tc := range []struct{ q string }{
		{`SELECT repo FROM runs`}, {`SELECT repo FROM run_repos`}, {`SELECT repo FROM tickets`},
		{`SELECT repo FROM surfaces`}, {`SELECT repo FROM leases`},
	} {
		var got string
		if err := s.db.QueryRowContext(ctx, tc.q).Scan(&got); err != nil || got != github {
			t.Errorf("%s = %q, %v; want %q", tc.q, got, err, github)
		}
	}
	if err := s.SaveTicket(ctx, Ticket{RunID: run.ID, Key: "XY-2", State: "queued", Repo: "GLOBEX-CORP/GLOBEX-WEB"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTicket(ctx, run.ID, "XY-2"); got.Repo != github {
		t.Errorf("a later ticket's repo = %q, want %q", got.Repo, github)
	}
	if later := newRepoRun(t, s, "globex-corp/globex-web"); later.Repo != github {
		t.Errorf("a later run's repo = %q, want %q", later.Repo, github)
	}
	// GitHub's spelling stands even against a capitalised one afm held first.
	if err := s.SetRepoName(ctx, "o/web"); err != nil {
		t.Fatal(err)
	}
	if r := newRepoRun(t, s, "O/Web"); r.Repo != "o/web" {
		t.Errorf("repo = %q, want GitHub's o/web", r.Repo)
	}
}

// Migration 63 rewrites every run's rows to one spelling of each repo,
// the one with capitals, and leaves a store with none to rewrite alone.
func TestMigration63NormalisesRepoNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations[:62] {
		if _, err := db.ExecContext(ctx, m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", 62)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO runs (id, repo, epic, started_by, state, started_at) VALUES (19, 'org/web', 'E', 'ann', 'running', '2026-12-08T00:00:00Z')`,
		`INSERT INTO run_repos (run_id, seq, repo, dir, remote, base, worktrees) VALUES (19, 0, 'org/web', '/src/web', 'origin', 'main', '/wt')`,
		`INSERT INTO tickets (run_id, key, state, branch, pr, attempts, updated_at, repo) VALUES (19, 'XY-1', 'held', '', 0, 0, '2026-12-08T00:00:00Z', 'Org/Web')`,
		`INSERT INTO tickets (run_id, key, state, branch, pr, attempts, updated_at, repo) VALUES (19, 'XY-2', 'held', '', 0, 0, '2026-12-08T00:00:00Z', 'o/api')`,
		`INSERT INTO surfaces (run_id, repo, name, paths, contract, owner, additive) VALUES (19, 'org/web', 'db', '[]', '', 'XY-1', 0)`,
		`INSERT INTO leases (id, run_id, repo, surface, ticket_key, state, reason, created_at, updated_at)
		 VALUES (1, 19, 'org/web', 'db', 'XY-1', 'granted', '', '2026-12-08T00:00:00Z', '2026-12-08T00:00:00Z')`,
	} {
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
	for _, tc := range []struct{ q, want string }{
		{`SELECT repo FROM runs WHERE id = 19`, "Org/Web"},
		{`SELECT repo FROM run_repos WHERE run_id = 19`, "Org/Web"},
		{`SELECT repo FROM tickets WHERE key = 'XY-1'`, "Org/Web"},
		{`SELECT repo FROM tickets WHERE key = 'XY-2'`, "o/api"},
		{`SELECT repo FROM surfaces WHERE name = 'db'`, "Org/Web"},
		{`SELECT repo FROM leases WHERE id = 1`, "Org/Web"},
	} {
		var got string
		if err := s.db.QueryRowContext(ctx, tc.q).Scan(&got); err != nil || got != tc.want {
			t.Errorf("%s = %q, %v; want %q", tc.q, got, err, tc.want)
		}
	}
}

// An answer a person already carried out by hand is marked applied with
// who and when, so afm never applies it; one open, or applied already, is
// refused.
func TestADecisionMarkedAppliedByHandIsNotApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/web")
	d := fileTestDecision(t, s, run.ID, "DEV-137")
	if _, err := s.MarkPersonDecisionAppliedByHand(ctx, d.ID, "naresh", "moved it in Jira"); !errors.Is(err, ErrClosed) {
		t.Errorf("marking an open decision applied = %v, want ErrClosed", err)
	}
	if _, err := s.AnswerPersonDecision(ctx, d.ID, 1, "", "naresh"); err != nil {
		t.Fatal(err)
	}
	got, err := s.MarkPersonDecisionAppliedByHand(ctx, d.ID, "naresh", "moved it in Jira")
	if err != nil {
		t.Fatalf("MarkPersonDecisionAppliedByHand: %v", err)
	}
	if !got.AppliedAt.Equal(fixedNow) || got.AppliedBy != "naresh" || got.AppliedNote != "moved it in Jira" {
		t.Errorf("marked = applied %v by %q (%q), want now by naresh with the note", got.AppliedAt, got.AppliedBy, got.AppliedNote)
	}
	if ds, _ := s.RepoUnappliedPersonDecisions(ctx, run.ID); len(ds) != 0 {
		t.Errorf("RepoUnappliedPersonDecisions = %+v, want none", ds)
	}
	if _, err := s.MarkPersonDecisionAppliedByHand(ctx, d.ID, "ann", ""); !errors.Is(err, ErrClosed) {
		t.Errorf("marking it twice = %v, want ErrClosed", err)
	}
	if err := s.MarkPersonDecisionApplied(ctx, d.ID); !errors.Is(err, ErrClosed) {
		t.Errorf("afm applying it after = %v, want ErrClosed", err)
	}
}
