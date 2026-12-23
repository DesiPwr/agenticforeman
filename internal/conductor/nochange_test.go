package conductor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// A worker whose builder committed nothing pushes no branch: that is no file
// changed too, but a head the remote does not hold is still a push lost.
func TestAWorkerThatPushedNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		noHead   bool
		commits  []string
		readErr  error
		wantNone bool
	}{
		{name: "nothing committed", wantNone: true},
		{name: "commits never pushed", commits: []string{"feat: lost"}},
		{name: "head unknown here", readErr: errors.New("bad object")},
		{name: "no head", noHead: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, online("ann", 1))
			f.rw.run.Unchanged = func(_ context.Context, branch, _ string) ([]string, bool, error) {
				if branch != "" {
					t.Errorf("asked to fetch %q, which the remote lacks", branch)
				}
				return tt.commits, true, tt.readErr
			}
			head := startingHead(t, f.remote, tt.noHead)
			done := f.build("ann")
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1, Repos: []string{"acme/web"}})
			if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
				Branch: "afm/dev-7", Head: head, Why: "ran the repair"}); err != nil {
				t.Fatalf("Result: %v", err)
			}
			checkPushedNothing(t, wait(t, done).err, tt.wantNone)
			if n := f.prs.count(); n != 0 {
				t.Errorf("opened %d pull requests, want none", n)
			}
		})
	}
}

// With the review placed on another machine, the record is still the
// builder's report, never what the reviewer said, whether the builder
// pushed empty commits or nothing.
func TestAReviewElsewhereKeepsTheBuildersReportInTheRecord(t *testing.T) {
	t.Parallel()
	for _, pushed := range []bool{true, false} {
		t.Run(fmt.Sprintf("pushed %v", pushed), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, online("ann", 1), online("bob", 1))
			f.rw.run.ReviewConnectors = []string{"pg"}
			f.rw.run.Unchanged = func(context.Context, string, string) ([]string, bool, error) { return nil, true, nil }
			_, _ = f.desk.Work(ctx, "bob", &workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"pg"}})
			done := f.build("ann")
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
			head := startingHead(t, f.remote, false)
			if pushed {
				head = pushBranch(t, f.remote)
			}
			if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
				Branch: "afm/dev-7", Head: head, Why: "repaired 3 rows"}); err != nil {
				t.Fatal(err)
			}
			r := ask(t, f.desk, workerproto.WorkRequest{Machine: "bob", Slots: 1, Connectors: []string{"pg"}})
			if err := f.desk.Result(ctx, "bob", &workerproto.Result{Lease: r.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
				Branch: "afm/dev-7", Head: head, Why: "the review gate passed"}); err != nil {
				t.Fatal(err)
			}
			checkSummary(t, wait(t, done).err, "repaired 3 rows")
		})
	}
}

// A review alone has no builder's report to record: what the reviewer says
// is not one.
func TestAReviewAloneRecordsNoBuildersReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	f.rw.run.Unchanged = func(context.Context, string, string) ([]string, bool, error) { return nil, true, nil }
	head := pushBranch(t, f.remote)
	done := make(chan built, 1)
	go func() {
		pr, err := f.rw.Review(ctx, "ann", ticket, scheduler.WorkOrder{})
		done <- built{pr, err}
	}()
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: head, Why: "reviewed on ann"}); err != nil {
		t.Fatal(err)
	}
	checkSummary(t, wait(t, done).err, "")
}

// checkSummary checks err is a NoChange carrying summary.
func checkSummary(t *testing.T, err error, summary string) {
	t.Helper()
	var none *ship.NoChange
	if !errors.As(err, &none) {
		t.Fatalf("err = %v; want a NoChange", err)
	}
	if none.Summary != summary {
		t.Errorf("summary = %q; want %q", none.Summary, summary)
	}
}

// startingHead is where a worker that commits nothing stays, the remote's
// main; empty for none.
func startingHead(t *testing.T, remote string, none bool) string {
	t.Helper()
	if none {
		return ""
	}
	head, err := remoteHead(context.Background(), remote, "main")
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// checkPushedNothing checks a build that pushed nothing ended with a
// NoChange, or else told the missing branch.
func checkPushedNothing(t *testing.T, err error, wantNone bool) {
	t.Helper()
	var none *ship.NoChange
	if got := errors.As(err, &none); got != wantNone {
		t.Fatalf("Build = %v; want a NoChange: %v", err, wantNone)
	}
	if !wantNone && (err == nil || !strings.Contains(err.Error(), "no such branch")) {
		t.Errorf("Build = %v; want the missing branch told", err)
	}
	if wantNone && (none.Summary != "ran the repair" || none.Branch != "afm/dev-7") {
		t.Errorf("NoChange = %+v", none)
	}
}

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
