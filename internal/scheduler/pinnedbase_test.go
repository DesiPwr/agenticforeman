package scheduler

import (
	"context"
	"strings"
	"testing"
)

// A worker round for a pull request whose base moved that leaves
// it still conflicting is not granted again each poll: after the run's fix
// rounds the ticket stalls for a person, naming the files that conflict.
func TestAPinnedWorkerRoundThatLeavesTheBaseConflictingStallsAfterTheFixRounds(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 1, map[string]int{"ann-mbp": 1})
	ow := &orderedWorkers{fakeWorkers: w, orders: map[string]WorkOrder{}}
	r.workers = ow
	r.shipper.autoMerge = false
	pin(t, r, "DEV-1", "ann-mbp")
	close(w.release)
	close(r.builder.release)
	b := newBases("b1")
	s := r.scheduler(t, 1)
	s.cfg.CIRounds = 2
	s.d.Bases = b
	done := runAsync(context.Background(), s)
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	// The base moves under the pull request, and no round the worker
	// builds resolves it.
	b.mu.Lock()
	b.conflicts["DEV-1"] = []string{"internal/a.go", "README.md"}
	b.mu.Unlock()
	b.move("b2")
	// The run ends once DEV-1 stalls, as nothing else is left in it.
	if err := finish(t, done); err != nil && !strings.Contains(err.Error(), "DEV-1") {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q; want stalled", got)
	}
	if n := w.buildsOf("DEV-1"); n != 3 {
		t.Errorf("DEV-1 built %d times on ann-mbp; want 3, its build and 2 base rounds, then no more", n)
	}
	comments := strings.Join(r.tracker.commentsOn("DEV-1"), "\n")
	for _, want := range []string{"internal/a.go", "README.md", "2 "} {
		if !strings.Contains(comments, want) {
			t.Errorf("comments %q do not name %q", comments, want)
		}
	}
	// Each round tells the worker to merge the base before its builder runs.
	w.mu.Lock()
	e := ow.orders["DEV-1"].Earlier
	w.mu.Unlock()
	if e == nil || !e.MergeBase || !strings.Contains(e.Round, "internal/a.go") {
		t.Errorf("the round's earlier work = %+v; want the base merged first, naming internal/a.go", e)
	}
	if len(b.mergedInto()) != 0 {
		t.Errorf("the conductor merged the base into %v; want every round on ann-mbp", b.mergedInto())
	}
}
