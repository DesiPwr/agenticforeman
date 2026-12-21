package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// waitingLoop is a loop with DEV-1's pull request open and the base at b1
// already fetched, so each checkBase is one pass of the loop within a poll.
func waitingLoop() *loop {
	l := newLoop()
	l.results = make(chan result, 1)
	l.baseDue, l.baseHead = false, "b1"
	l.waiting["DEV-1"] = waitingPR{pr: 100, sb: sandbox.Sandbox{Key: "DEV-1"}, session: "sess-DEV-1"}
	return l
}

func TestHistoryIsCheckedAgainAfterTheReviewsFixTurns(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	// The merge is clean, so the builder never resolves anything; the
	// rewrite can only have come from the review gate's fix turns.
	b.conflicts["DEV-1"] = []string{"a.go"}
	b.resolveErr["DEV-1"] = fmt.Errorf("sandbox DEV-1: %w", sandbox.ErrRebased)
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertStalledNaming(t, r, []string{sandbox.ErrRebased.Error(), "review"})
	r.shipper.mu.Lock()
	pushes := r.shipper.publishes["DEV-1"]
	r.shipper.mu.Unlock()
	if pushes != 1 {
		t.Errorf("published %d times, want only the first: a rewritten history must not be pushed", pushes)
	}
	if !slices.Equal(b.tips, []string{"tip-DEV-1"}) {
		t.Errorf("checked the history against tips %v, want the branch's tip before the merge", b.tips)
	}
}

func TestConflictsAreReadAgainBeforeAWaitingUpdateStarts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "s", Paths: []string{"s/**"}}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"s"}}, {Key: "DEV-2", Produces: []string{"s"}}}, nil)
	s := r.planned(t, 1, p)
	b := newBases("b1")
	s.d.Bases = b
	b.conflicts["DEV-1"] = []string{"s/a.go"}
	l := waitingLoop()
	l.inflight["DEV-2"] = true

	s.checkBase(ctx, l)
	if l.inflight["DEV-1"] {
		t.Fatal("the update started while DEV-2, in its conflict set, was building")
	}
	// A person resolves the conflict by pushing to the pull request, then
	// DEV-2 finishes.
	b.mu.Lock()
	delete(b.conflicts, "DEV-1")
	b.mu.Unlock()
	delete(l.inflight, "DEV-2")
	s.checkBase(ctx, l)

	if l.inflight["DEV-1"] {
		t.Error("started an update for a pull request that merges cleanly again")
	}
	if _, ok := l.waiting["DEV-1"]; !ok {
		t.Error("DEV-1 no longer waits for its merge")
	}
	if n := b.checked("DEV-1@b1"); n != 2 {
		t.Errorf("read the conflicts %d times, want again before the update would start", n)
	}
	if got := r.surfacesIn(t, store.LeaseGranted); len(got) != 0 {
		t.Errorf("leases still granted %v, want none once no update starts", got)
	}
}

func TestFailedConflictCheckIsRetriedOncePerPoll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	b := newBases("b2")
	s.d.Bases = b
	b.checkErr["DEV-1"] = errors.New("fetch the pull request's branch: couldn't find remote ref")
	l := waitingLoop()
	l.baseHead = "b2"

	for range 5 {
		s.checkBase(ctx, l)
	}
	if n := b.checked("DEV-1@b2"); n != 1 {
		t.Errorf("checked %d times in one poll, want once", n)
	}
	l.baseDue = true // the next poll
	for range 5 {
		s.checkBase(ctx, l)
	}
	if n := b.checked("DEV-1@b2"); n != 2 {
		t.Errorf("checked %d times over two polls, want twice", n)
	}
}

func TestSurfaceHeldByAnotherTicketIsLoggedAsAWait(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	s.d.Surfaces = &scripted{Store: r.store, grants: []error{fmt.Errorf("api: %w", store.ErrLeaseHeld), errBroken}}
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	l := newLoop()
	for range 2 {
		if s.mayUpdate(ctx, l, "DEV-1") {
			t.Fatal("the update may start without its surfaces")
		}
	}

	var got []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "base update waits") {
			got = append(got, line)
		}
	}
	if len(got) != 2 {
		t.Fatalf("wait lines = %q, want one per reason", got)
	}
	if !strings.Contains(got[0], "level=INFO") || !strings.Contains(got[0], "waits for a surface it produces") {
		t.Errorf("held surface logged as %q, want an info line saying it waits for the surface", got[0])
	}
	if !strings.Contains(got[1], "level=WARN") || !strings.Contains(got[1], errBroken.Error()) {
		t.Errorf("failed grant logged as %q, want a warning carrying the error", got[1])
	}
}
