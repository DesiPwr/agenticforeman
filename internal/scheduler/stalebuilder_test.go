package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// endedPID is a process id no system gives out, so a builder recorded
// with it has ended.
const endedPID = 1 << 22

// `afm rework` was refused over a builder
// session that had ended the day before, with no worktree and no process
// left. A ticket in review whose builder record names a process that is
// gone, and whose worktree was removed, sent back with rework, gets a
// builder and a fresh worktree on its pull request's branch, and afm logs
// that it ignored the record.
func TestReworkWithAStaleBuilderRecordAndNoWorktreeGetsABuilderOnItsBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, pc, s := reworkRig(t, 2)
	logs := &lockedBuffer{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	r.tracker.state["DEV-1"] = "In Review"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateReview, Branch: "afm/dev-1-old-title", PR: leftPR, Attempts: 1}, "sess-DEV-1")
	reviewed(t, r, r.runID, "DEV-1", cleanReview)
	r.openPR()
	other, err := r.store.CreateRun(ctx, store.Run{Epic: "other", StartedBy: "test", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	// The record a builder of this afm left when its process ended, its
	// worktree since removed.
	if _, err := r.store.TakeBuilder(ctx, store.Builder{TicketKey: "DEV-1", RunID: other.ID, Session: "ff72d1c7",
		Dir: filepath.Join(t.TempDir(), "removed"), PID: endedPID}); err != nil {
		t.Fatal(err)
	}

	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.askRework(t, "Rename the --run flag to --in.")
	waitFor(t, "the round to end", func() bool { return len(pc.said()) == 2 })
	waitForTicket(t, r, "DEV-1", StateReview, "")
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := r.resumes(); len(got) != 1 {
		t.Errorf("resumes = %q, want one builder round for the rework", got)
	}
	if got := r.sandboxes.madeOn(); !slices.Contains(got, "DEV-1 afm/dev-1-old-title") {
		t.Errorf("worktrees made on a branch = %q, want one on the pull request's branch afm/dev-1-old-title", got)
	}
	if _, err := r.store.GetBuilder(ctx, "DEV-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetBuilder after the run = %v, want the stale record freed", err)
	}
	if lines := logs.lines("ignored"); len(lines) == 0 || !containsAll(lines[0], []string{"DEV-1", "ff72d1c7"}) {
		t.Errorf("log lines = %q, want the ignored record logged with the ticket and its session", lines)
	}
}

// A person resumed a ticket whose draft pull request the live run
// still waits on, as afm resume does for a stuck draft. The run stops
// waiting on it and lists it again, to build it on its branch toward that
// pull request.
func TestReopenResumedTakesAStuckDraftTheRunStillWaitsOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateResumed, Branch: "afm/dev-1", PR: leftPR, Attempts: 1}, "sess-1")
	l := newLoop()
	l.seen["DEV-1"], l.left["DEV-1"] = true, true
	l.waiting["DEV-1"] = waitingPR{pr: leftPR}

	s.reopenResumed(context.Background(), l)

	if _, open := l.waiting["DEV-1"]; open {
		t.Error("the run still waits on DEV-1's pull request after a person resumed it")
	}
	if c := l.continuing["DEV-1"]; c == nil || c.branch != "afm/dev-1" || c.pr != leftPR || c.session != "sess-1" {
		t.Errorf("continuing = %+v, want DEV-1 built again on afm/dev-1 toward its pull request in sess-1", c)
	}
}
