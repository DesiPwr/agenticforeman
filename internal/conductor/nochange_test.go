package conductor

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A worker's pushed branch with no file changed opens no pull request: the
// build ends with what its builder recorded, and the lease ends.
func TestAWorkersBranchWithNoFileChangedOpensNoPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	var asked []string
	f.rw.run.Unchanged = func(_ context.Context, branch, head string) ([]string, bool, error) {
		asked = []string{branch, head}
		return []string{"chore: ran the repair"}, true, nil
	}
	done := f.build("ann")

	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
	head := pushBranch(t, f.remote)
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: head, Why: "repaired 3 rows"}); err != nil {
		t.Fatalf("Result: %v", err)
	}
	b := wait(t, done)
	var none *ship.NoChange
	if !errors.As(b.err, &none) {
		t.Fatalf("Build = %+v, %v; want a NoChange", b.pr, b.err)
	}
	if none.Branch != "afm/dev-7" || none.Summary != "repaired 3 rows" || !slices.Equal(none.Commits, []string{"chore: ran the repair"}) {
		t.Errorf("NoChange = %+v", none)
	}
	if want := []string{"afm/dev-7", head}; !slices.Equal(asked, want) {
		t.Errorf("asked of %v, want %v", asked, want)
	}
	if n := f.prs.count(); n != 0 {
		t.Errorf("opened %d pull requests, want none", n)
	}
	if _, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Error("the worker still holds the finished ticket")
	}
}
