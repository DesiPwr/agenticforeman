package conductor

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// a ticket whose next step is its review is granted to its worker
// as a review task alone, with the gate run there and no builder, and once
// the review passes on the branch as pushed the conductor opens its pull
// request as after a build.
func TestAReviewAloneIsGrantedAsAReviewTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	head := pushBranch(t, f.remote)
	done := make(chan built, 1)
	go func() {
		pr, err := f.rw.Review(ctx, "ann", ticket, scheduler.WorkOrder{})
		done <- built{pr, err}
	}()
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if g.Task != workerproto.TaskReview || g.Role != hub.RoleReviewer || !g.Gate.Here || g.Plan.Branch != "afm/dev-7" {
		t.Fatalf("grant = %+v; want a review task with the gate here on afm/dev-7", g)
	}
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone,
		Branch: "afm/dev-7", Head: head, Why: "reviewed on ann"}); err != nil {
		t.Fatal(err)
	}
	if b := wait(t, done); b.err != nil || b.pr.Branch != "afm/dev-7" {
		t.Fatalf("Review = %+v, %v; want the pull request from afm/dev-7", b.pr, b.err)
	}
	if got := f.kinds(t); !slices.Contains(got, EventPROpened) {
		t.Errorf("events = %v; want the pull request opened", got)
	}
}
