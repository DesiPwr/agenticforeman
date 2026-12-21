package plan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/reference"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// refClone is a git clone with one commit, and that commit.
func refClone(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	writeText(t, filepath.Join(dir, "calls", "reasons.md"), "reasons\n")
	run("add", ".")
	run("commit", "-q", "-m", "reasons")
	return dir, run("rev-parse", "HEAD")
}

// writableAfter gives dir's directories their write bits back once the
// test ends, so the read-only copies in it can be removed.
func writableAfter(t *testing.T, dir string) string {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o750)
			}
			return nil
		})
	})
	return dir
}

// A ticket naming a listed repo by its short name at a commit the clone
// lacks, even after a fetch, is held with that reason rather than given
// the clone's HEAD.
func TestPlannerHoldsATicketWhoseShortNamedCommitIsUnknown(t *testing.T) {
	t.Parallel()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	src, _ := refClone(t)
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M")}}
	p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo,
		References: []reference.Repo{{Repo: "acme/prototypes", Path: src}}, ReferenceRoot: writableAfter(t, t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	tickets := []Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "The reasons in the design at prototypes commit 0bad0bad."},
		{Key: "BILL-13", Title: "Show totals", Description: "Totals."},
	}
	pl, err := p.Plan(context.Background(), tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(pl.HeldTickets) != 1 || pl.HeldTickets[0].Key != "BILL-12" || !strings.Contains(pl.HeldTickets[0].Reason, "0bad0bad") {
		t.Errorf("held = %+v, want BILL-12 held naming 0bad0bad", pl.HeldTickets)
	}
}

// A ticket naming a repo and ref the pack does not list is put to a person
// as the architect's question and held, not left to its builder; a ticket
// naming a listed one is planned, and the architect reads its copy.
func TestPlannerAsksAboutAnUnlistedReferenceRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	repo := t.TempDir()
	gitRepo(t, repo)
	src, commit := refClone(t)
	root := writableAfter(t, t.TempDir())
	rt := &fakeRunner{replies: []string{invoiceSurfaces, classify("produces", "M")}}
	p, err := NewPlanner(newArchitect(t, st, r.ID, rt), st, PlannerConfig{RunID: r.ID, Repo: repo,
		References: []reference.Repo{{Repo: "acme/proto", Path: src}}, ReferenceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	tickets := []Ticket{
		{Key: "BILL-12", Title: "Invoice API", Description: "Reasons from acme/proto at " + commit[:8] + "."},
		{Key: "BILL-13", Title: "Show totals", Description: "Copy from other/designs at 1234abcd."},
	}
	pl, err := p.Plan(ctx, tickets)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(pl.HeldTickets) != 1 || pl.HeldTickets[0].Key != "BILL-13" || !strings.Contains(pl.HeldTickets[0].Reason, "other/designs") {
		t.Errorf("held = %+v, want BILL-13 held naming other/designs", pl.HeldTickets)
	}
	if _, ok := pl.Ticket("BILL-12"); !ok {
		t.Error("BILL-12 is not planned")
	}
	ds, err := st.TicketPersonDecisions(ctx, "BILL-13")
	if err != nil || len(ds) != 1 {
		t.Fatalf("BILL-13's questions = %+v, %v; want one", ds, err)
	}
	d := ds[0]
	if d.Asker != hub.RoleArchitect || d.Kind != store.PersonDecisionOperator || !slices.Equal(d.Hold, []string{"BILL-13"}) ||
		!strings.Contains(d.Question, "other/designs") || !strings.Contains(d.Question, "1234abcd") || len(d.Options) < 2 {
		t.Errorf("question = %+v, want the architect asking about other/designs at 1234abcd, holding BILL-13", d)
	}
	dir := filepath.Join(root, "acme", "proto", commit)
	last := rt.reqs[len(rt.reqs)-1]
	if !strings.Contains(last.Prompt, dir) {
		t.Errorf("BILL-12's classification does not state the copy at %s:\n%s", dir, last.Prompt)
	}
	if i := slices.Index(last.Args, dir); i < 1 || last.Args[i-1] != "--add-dir" {
		t.Errorf("architect args = %q, want --add-dir %s", last.Args, dir)
	}
}
