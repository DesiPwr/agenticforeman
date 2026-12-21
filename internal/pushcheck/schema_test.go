package pushcheck

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestSchemaChangeIsWhatTheBranchChangesInDBOwnedSurfaces(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	dir := repo(t)

	// No DB-owned surface yet: a migration file is nothing to review.
	write(t, dir, "db/0002_add_total.sql", "ALTER TABLE invoices ADD COLUMN total INTEGER;\n")
	write(t, dir, "api/x.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "work")
	files, diff, err := c.SchemaChange(ctx, "DEV-2", dir, "afm/dev-2")
	if err != nil || len(files) != 0 || diff != "" {
		t.Fatalf("SchemaChange with no DB-owned surface = %v, %q, %v; want nothing", files, diff, err)
	}

	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "db.migrations", Paths: []string{"db/"}, Owner: "db"}); err != nil {
		t.Fatal(err)
	}
	files, diff, err = c.SchemaChange(ctx, "DEV-2", dir, "afm/dev-2")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, []string{"db/0002_add_total.sql"}) {
		t.Errorf("files = %v, want only the migration", files)
	}
	if !strings.Contains(diff, "ADD COLUMN total") || strings.Contains(diff, "package api") {
		t.Errorf("diff = %q, want the migration's change and nothing outside the surface", diff)
	}
}

// In a run of two repos, a DB-owned surface of o/api never covers a file of
// a ticket built in o/web, and the push check matches only o/web's surfaces.
func TestSchemaChangeAndPushCheckMatchOnlyTheTicketsRepo(t *testing.T) {
	ctx := context.Background()
	c := twoRepoChecker(t)
	dir := repo(t)
	write(t, dir, "db/0002_add_total.sql", "ALTER TABLE invoices ADD COLUMN total INTEGER;\n")
	write(t, dir, "api/x.go", "package api\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "work")

	files, diff, err := c.SchemaChange(ctx, "DEV-2", dir, "afm/dev-2")
	if err != nil || len(files) != 0 || diff != "" {
		t.Errorf("SchemaChange of an o/web ticket = %v, %q, %v; want nothing: the DB surface is o/api's", files, diff, err)
	}
	if err := c.Check(ctx, "DEV-2", dir, "afm/dev-2"); err != nil {
		t.Errorf("Check of an o/web ticket = %v, want it accepted: o/api's surfaces cover none of its files", err)
	}
	files, _, err = c.SchemaChange(ctx, "DEV-1", dir, "afm/dev-2")
	if err != nil || !slices.Equal(files, []string{"db/0002_add_total.sql"}) {
		t.Errorf("SchemaChange of an o/api ticket = %v, %v; want its migration", files, err)
	}
	if err := c.Check(ctx, "DEV-1", dir, "afm/dev-2"); err == nil || !strings.Contains(err.Error(), "o/api:backend") {
		t.Errorf("Check of an o/api ticket = %v, want it refused naming o/api:backend", err)
	}
}

// twoRepoChecker checks a run over o/api and o/web, where o/api has a
// DB-owned migrations surface on db/ and a backend surface on api/**;
// DEV-1 is built in o/api and DEV-2 in o/web.
func twoRepoChecker(t *testing.T) *Checker {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "naresh", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunRepos(ctx, run.ID, []store.RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	for _, sf := range []store.Surface{
		{RunID: run.ID, Repo: "o/api", Name: "migrations", Paths: []string{"db/"}, Owner: "db"},
		{RunID: run.ID, Repo: "o/api", Name: "backend", Paths: []string{"api/**"}},
	} {
		if err := st.SaveSurface(ctx, sf); err != nil {
			t.Fatal(err)
		}
	}
	for key, repo := range map[string]string{"DEV-1": "o/api", "DEV-2": "o/web"} {
		if err := st.SaveTicket(ctx, store.Ticket{RunID: run.ID, Key: key, Repo: repo, State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := New(st, run.ID, "main", "origin")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSchemaChangeOfAnUnreadableBranchFails(t *testing.T) {
	c, st, runID := setup(t)
	ctx := context.Background()
	if err := st.SaveSurface(ctx, store.Surface{RunID: runID, Name: "db.migrations", Paths: []string{"db/"}, Owner: "db"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.SchemaChange(ctx, "DEV-2", repo(t), "no-such-branch"); err == nil {
		t.Error("SchemaChange of a missing branch returned no error")
	}
}
