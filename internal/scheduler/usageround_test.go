package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// finishMoved lets the moved turn's worker build end and collects its
// result, as the run's loop would.
func finishMoved(t *testing.T, s *Scheduler, l *loop, w *orderedWorkers) {
	t.Helper()
	if key := workerStarted(t, w.fakeWorkers); key != "DEV-1" {
		t.Fatalf("worker started %s, want DEV-1", key)
	}
	close(w.release)
	res := <-l.results
	if res.err != nil || res.pr == nil {
		t.Fatalf("the moved turn ended %+v, want its pull request", res)
	}
	s.collect(context.Background(), l, res)
	if _, ok := l.waiting["DEV-1"]; !ok {
		t.Fatal("DEV-1 does not wait in review again after its moved turn")
	}
}

// A review fix round moved to a worker for plan usage
// is answered as one on the conductor is: once the worker's push lands,
// afm replies on the pull request and asks the reviewer to review again,
// and the round is recorded and counted.
func TestAReviewRoundMovedForUsageRepliesAndAsksForAReReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l, w, _ := usageMoveRig(t, map[string]float64{Conductor: 0.85, "ann-mbp": 0.2})
	fr := &fakeReviewer{}
	s.d.Reviews = fr
	s.checkPRChanges(ctx, l, "DEV-1")
	if _, still := l.waiting["DEV-1"]; still {
		t.Fatalf("the review fix round did not move (waits %q)", l.awaiting["DEV-1"])
	}
	if _, comments, _ := fr.state(); len(comments) != 0 {
		t.Fatalf("afm replied %q before the worker pushed the changes", comments)
	}
	finishMoved(t, s, l, w)
	_, comments, rerequests := fr.state()
	if len(comments) != 1 || !strings.Contains(comments[0], "round 1 of 2") || !strings.Contains(comments[0], "Please review again") {
		t.Errorf("replies on the pull request = %q, want one for round 1 of 2 asking for a re-review", comments)
	}
	if len(rerequests) != 1 || rerequests[0] != "ann" {
		t.Errorf("re-review requests = %v, want ann", rerequests)
	}
	if got := r.changeKinds(t); len(got) != 1 || got[0] != EventChangesRound {
		t.Errorf("changes events = %v, want one round", got)
	}
	if cs := l.changeState("DEV-1"); cs.rounds != 1 || !cs.handled[13] {
		t.Errorf("change state = %+v, want round 1 with ann's review acted on", cs)
	}
}

// A CI fix round moved to a worker for plan usage is
// recorded and counted, so the pull request waits again with its rounds
// and, once they are spent, CI stalls rather than moving round after round.
func TestACIRoundMovedForUsageCountsTowardTheRoundCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, s, l, w, _ := usageMoveRig(t, map[string]float64{Conductor: 0.85, "ann-mbp": 0.2})
	wp := l.waiting["DEV-1"]
	wp.ci.rounds = 1
	l.waiting["DEV-1"] = wp
	// Its log names a file the branch changed, so it goes to a fix round,
	// not a rerun.
	st := github.CIStatus{HeadSHA: "abc123", Changed: []string{"internal/sum.go"},
		Failed: []github.FailedCheck{{Name: "make test", JobID: 7, Log: "internal/sum.go:3: FAIL TestSum"}}}
	s.ciFailed(ctx, l, "DEV-1", st)
	if _, still := l.waiting["DEV-1"]; still {
		t.Fatalf("the CI fix round did not move (waits %q)", r.ticket(t, "DEV-1").Waits)
	}
	finishMoved(t, s, l, w)
	if got := l.waiting["DEV-1"].ci.rounds; got != 2 {
		t.Errorf("CI rounds after the moved round = %d, want 2", got)
	}
	evs, err := r.store.ListSubjectEvents(ctx, r.runID, "DEV-1", EventCIFixRound)
	if err != nil || len(evs) != 1 {
		t.Fatalf("CI fix round events = %v (%v), want one", evs, err)
	}
	var b ciBody
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil || b.Round != 2 {
		t.Errorf("CI fix round = %+v (%v), want round 2", b, err)
	}

	// Its rounds spent, CI red again stalls it; no third round moves.
	st.HeadSHA, st.Failed[0].JobID = "def456", 8
	s.ciFailed(ctx, l, "DEV-1", st)
	if _, still := l.waiting["DEV-1"]; still || !l.inflight["DEV-1"] {
		t.Fatal("CI red after the last round did not stall the ticket")
	}
	<-l.results
	if l.moved["DEV-1"] != nil {
		t.Error("a third round moved to a worker after the rounds were spent")
	}
}
