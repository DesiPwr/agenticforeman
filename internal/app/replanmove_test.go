package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// runningWith is a running run of Next in o/r with key saved in state.
func runningWith(t *testing.T, st *store.Store, key, state string) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: "Next", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: key, State: state}); err != nil {
		t.Fatal(err)
	}
	return r
}

// A ticket resumed with --replan and planned again in a new run
// leaves its old, still running run once the new plan is approved: the
// old run's row is moved, naming the new run, so only the new run builds
// it.
func TestApprovingAPlanMovesItsTicketOutOfAnOlderRunningRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	old := runningWith(t, f.st, "DEV-50", scheduler.StateResumed)
	r := plannedWith(t, f.st, planRunOptions(t), true)

	if _, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	got, err := f.st.GetTicket(ctx, old.ID, "DEV-50")
	if err != nil || got.State != scheduler.StateMoved || got.MovedTo != r.ID {
		t.Errorf("DEV-50 in run %d = %+v, %v; want moved to run %d", old.ID, got, err, r.ID)
	}
}

// Afm resume --replan of a ticket its running run holds puts it
// back in the tracker's ready status for a new plan, with the note kept,
// but leaves it held in that run, which would otherwise build it again on
// the plan the person asked to replace.
func TestResumeReplanInARunningRunLeavesItForANewPlan(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	res, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: "needs cfx_end_rows", By: "ana", Replan: true, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.st.GetTicket(ctx, f.run.ID, "DEV-31")
	if err != nil || got.State != scheduler.StateHeld || got.Waits != scheduler.WaitNewPlan {
		t.Errorf("DEV-31 = %+v, %v; want held waiting %q", got, err, scheduler.WaitNewPlan)
	}
	if !strings.Contains(res.Replan, "new plan") {
		t.Errorf("resume says %q, want it to say it waits for a new plan", res.Replan)
	}
	if len(q.moves) != 1 || !strings.HasPrefix(q.moves[0], "DEV-31 ") {
		t.Errorf("tracker moves = %v, want DEV-31 back to ready", q.moves)
	}
	kept, err := f.st.ListResumes(ctx, "DEV-31")
	if err != nil || len(kept) != 1 || kept[0].Note != "needs cfx_end_rows" {
		t.Errorf("resumes kept = %+v, %v; want the note for the new run's builder", kept, err)
	}
}

// A plan whose ticket has a builder at work in another running
// run is refused at approval, naming that run, and changes nothing: a
// ticket builds in one run.
func TestApprovingAPlanWhoseTicketBuildsInAnotherRunningRunIsRefused(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	old := runningWith(t, f.st, "DEV-50", scheduler.StateBuilding)
	r := plannedWith(t, f.st, planRunOptions(t), true)

	_, err := f.b.ApprovePlan(ctx, api.RunRef(r.ID), "ann")
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "DEV-50") || !strings.Contains(err.Error(), fmt.Sprintf("run %d", old.ID)) {
		t.Fatalf("approve = %v; want a conflict naming DEV-50 and run %d", err, old.ID)
	}
	saved, err := f.st.GetPlan(ctx, r.ID)
	if err != nil || saved.Approved() {
		t.Errorf("plan of run %d approved = %v, %v; want it still waiting", r.ID, saved.Approved(), err)
	}
	got, err := f.st.GetTicket(ctx, old.ID, "DEV-50")
	if err != nil || got.State != scheduler.StateBuilding {
		t.Errorf("DEV-50 in run %d = %+v, %v; want still building", old.ID, got, err)
	}
}

// With no run named, afm hold and afm drop act on the running run
// where the ticket is building or queued, not the newest run that has it,
// which may be stopped.
func TestHoldAndDropActOnTheRunWhereTheTicketIsLive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	b := &backend{st: st}
	live := runningWith(t, st, "DEV-1", scheduler.StateBuilding)
	if err := st.SaveTicket(ctx, store.Ticket{RunID: live.ID, Key: "DEV-2", State: scheduler.StateQueued}); err != nil {
		t.Fatal(err)
	}
	newer, err := st.CreateRun(ctx, store.Run{Epic: "Next", StartedBy: "n", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DEV-1", "DEV-2"} {
		if err := st.SaveTicket(ctx, store.Ticket{RunID: newer.ID, Key: key, State: scheduler.StateHeld}); err != nil {
			t.Fatal(err)
		}
	}

	h, err := b.HoldTicket(ctx, api.Latest, "DEV-1", api.HoldOptions{Reason: "lease", By: "ann"})
	if err != nil || h.RunID != live.ID {
		t.Errorf("hold DEV-1 = %+v, %v; want it held in run %d", h, err, live.ID)
	}
	d, err := b.DropTicket(ctx, api.Latest, "DEV-2", api.DropOptions{Reason: "replanned", By: "ann"})
	if err != nil || d.RunID != live.ID {
		t.Errorf("drop DEV-2 = %+v, %v; want it dropped from run %d", d, err, live.ID)
	}
	// Named, the run is the one named, as before.
	if _, err := b.HoldTicket(ctx, api.RunRef(newer.ID), "DEV-1", api.HoldOptions{Reason: "x", By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("hold in stopped run %d: err = %v, want a conflict", newer.ID, err)
	}
}
