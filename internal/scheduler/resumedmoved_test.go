package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// keepingWorkers are orderedWorkers that publish as the conductor's desk
// does: a build of earlier work keeps its open pull request, and any other
// is refused by GitHub, as the ticket's branch already has one open.
type keepingWorkers struct {
	*orderedWorkers
}

func (k *keepingWorkers) BuildOrdered(ctx context.Context, machine string, t tracker.Ticket, wo WorkOrder) (github.PR, error) {
	k.mu.Lock()
	k.orders[t.Key] = wo
	k.mu.Unlock()
	if _, err := k.Build(ctx, machine, t); err != nil {
		return github.PR{}, err
	}
	if wo.Earlier == nil || wo.Earlier.PR == 0 {
		return github.PR{}, fmt.Errorf("gh pr create: exit status 1: a pull request for branch %q already exists", "afm/dev-1")
	}
	return github.PR{Number: wo.Earlier.PR, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", wo.Earlier.PR)}, nil
}

// A ticket a person resumed into a new run, whose earlier run's
// row is moved with its branch and open pull request 12, is taken up as
// earlier work: the worker's grant carries pull request 12, its builder is
// told of it, and the run waits on 12 rather than open another.
func TestATicketResumedIntoANewRunBuildsOnAWorkerTowardItsOpenPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, fw := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	r.placement = workerPlacement{}
	r.shipper.autoMerge = false
	w := &keepingWorkers{&orderedWorkers{fakeWorkers: fw, orders: map[string]WorkOrder{}}}
	r.workers = w
	earlier := r.runID
	later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: earlier, Key: "DEV-1", State: StateStalled, Branch: "afm/dev-1", PR: 12, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.MoveTicket(ctx, earlier, "DEV-1", StateMoved, later.ID); err != nil {
		t.Fatal(err)
	}
	r.shipper.mu.Lock()
	r.shipper.published["DEV-1"] = 12 // open on GitHub since the earlier run
	r.shipper.mu.Unlock()
	r.runID = later.ID

	done := runAsync(ctx, r.scheduler(t, 1))
	if key := workerStarted(t, fw); key != "DEV-1" {
		t.Fatalf("worker started %s; want DEV-1", key)
	}
	close(fw.release)
	close(r.builder.release)
	waitFor(t, "the new run to wait on a pull request or stall", func() bool {
		tk, err := r.store.GetTicket(ctx, later.ID, "DEV-1")
		return err == nil && (tk.State == StateReview || tk.State == StateStalled)
	})
	if tk := r.ticket(t, "DEV-1"); tk.State != StateReview || tk.PR != 12 {
		t.Fatalf("DEV-1 = %s with PR %d; want it waiting on pull request 12", tk.State, tk.PR)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	fw.mu.Lock()
	o := w.orders["DEV-1"]
	fw.mu.Unlock()
	e := o.Earlier
	if e == nil || e.Branch != "afm/dev-1" || e.PR != 12 {
		t.Fatalf("earlier work = %+v; want branch afm/dev-1 and pull request 12", e)
	}
	if b := o.Brief("DEV-1", e.Branch, ""); !strings.Contains(b, "pull request 12") {
		t.Errorf("brief does not tell the builder of pull request 12:\n%s", b)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != 12 {
		t.Errorf("DEV-1 = %s with PR %d; want done with 12", tk.State, tk.PR)
	}
}

// An earlier run's pull request is earlier work when its row is in
// review, or was resumed (and then moved) to a new run; a stalled, done or
// closed row's is not taken up, nor a row without a branch.
func TestEarlierPRTakesUpAResumedOrMovedRowsPullRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state, branch string
		want          bool
	}{
		{StateReview, "afm/dev-1", true},
		{StateMoved, "afm/dev-1", true},
		{StateResumed, "afm/dev-1", true},
		{StateMoved, "", false},
		{StateStalled, "afm/dev-1", false},
		{StateDone, "afm/dev-1", false},
		{StateClosed, "afm/dev-1", false},
	} {
		t.Run(tc.state+"/"+tc.branch, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := newRig(t, "DEV-1")
			if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: tc.state, Branch: tc.branch, PR: 12}); err != nil {
				t.Fatal(err)
			}
			later, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "running"})
			if err != nil {
				t.Fatal(err)
			}
			r.runID = later.ID
			c := r.scheduler(t, 1).earlierPR(ctx, "DEV-1")
			if got := c != nil && c.pr == 12 && c.branch == tc.branch; got != tc.want {
				t.Errorf("earlierPR = %+v; want taken up %v", c, tc.want)
			}
		})
	}
}
