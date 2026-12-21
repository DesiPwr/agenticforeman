package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeReadier records the tickets whose drafts it was asked to mark ready.
type fakeReadier struct {
	mu    sync.Mutex
	asked []string
	err   error
}

func (f *fakeReadier) MarkReady(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, key)
	return f.err
}

func (f *fakeReadier) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (f *fakeCI) setStatuses(sts ...github.CIStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = sts
}

// With afm's review clean, the
// server restarted while CI ran, and the continued run waited on the pull
// request. Once CI passes the continued run asks for its draft to be
// marked ready, as a run that never stopped does, rather than leaving it
// to a later sweep.
func TestAPullRequestARunResumesAfterARestartIsMarkedReadyOnceCIPasses(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.autoMerge = false
	r.tracker.state["DEV-1"] = "In Review"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "dev-1-title-dev-1", PR: leftPR, Attempts: 1}, "sess-1")
	reviewed(t, r, r.runID, "DEV-1", cleanReview)
	r.openPR()
	ci := &fakeCI{statuses: []github.CIStatus{pendingOn("h1")}}
	ready := &fakeReadier{}

	ctx, cancel := context.WithCancel(context.Background())
	first := r.scheduler(t, 1)
	first.d.CI, first.d.Readier = ci, ready
	stopped := runAsync(ctx, first)
	waitFor(t, "CI pending on the pull request", func() bool { return hasCIEvent(t, r, EventCIPending) })
	cancel()
	if err := finish(t, stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("first start = %v, want stopped by the restart", err)
	}
	if got := ready.got(); len(got) != 0 {
		t.Fatalf("CI pending: asked to mark ready %v, want none", got)
	}

	ci.setStatuses(passedOn("h1"))
	s := r.scheduler(t, 1)
	s.d.CI, s.d.Readier = ci, ready
	done := runAsync(context.Background(), s)
	waitFor(t, "the continued run to ask for the draft to be marked ready", func() bool {
		return slices.Contains(ready.got(), "DEV-1")
	})
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := ready.got(); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("asked to mark ready %v, want DEV-1 once", got)
	}
}

// A mark the app could not make is logged and left to the sweep: the run
// goes on waiting on the pull request.
func TestAMarkReadyThatFailsLeavesThePullRequestWaiting(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, passedOn("h1"))
	ready := &fakeReadier{err: errors.New("GraphQL: not allowed")}
	s.d.Readier = ready
	done := runAsync(context.Background(), s)
	waitFor(t, "the run to ask for the draft to be marked ready", func() bool { return len(ready.got()) > 0 })
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done once a person merged it", tk.State)
	}
}

func hasCIEvent(t *testing.T, r *rig, kind string) bool {
	t.Helper()
	return slices.ContainsFunc(r.ciEvents(t), func(e store.Event) bool { return e.Kind == kind })
}
