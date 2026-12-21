package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// endedBounce is the rerun fixture with DEV-50 done in run ended, which
// ended as state, and a tracker that has it in status with Tess's comment
// after afm's merge comment.
func endedBounce(t *testing.T, state, status string) (*rerunFixture, *fakeBounces) {
	t.Helper()
	f := newRerunFixture(t)
	ctx := context.Background()
	f.b.cfg.Pack.Statuses.QAFailed = "QA Failed"
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.ended.ID, Key: "DEV-50", State: scheduler.StateDone, Branch: "afm/dev-50", PR: 50}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunState(ctx, f.ended.ID, state); err != nil {
		t.Fatal(err)
	}
	tr := &fakeBounces{fakeMover: fakeMover{status: map[string]string{"DEV-50": status, "DEV-30": "Done"}},
		said: map[string][]tracker.Comment{"DEV-50": {{Author: "afm", Body: "Merged: https://github.com/o/r/pull/50 as abc"},
			{Author: "Tess", Body: "Totals still show in dollars."}}}}
	f.b.cfg.Bounces = func() (bounceTracker, error) { return tr, nil }
	return f, tr
}

// A ticket QA sends back whose newest run stopped or finished is built
// again at once: afm starts a run of it alone on that run's
// approved plan, which takes the bounce with the tester's comments, and
// the bounce names that run on the ticket, its timeline and Home.
func TestABounceIntoAnEndedRunStartsARunOfIt(t *testing.T) {
	t.Parallel()
	for _, state := range []string{store.RunStopped, store.RunFinished} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			checkBounceIntoEndedRun(t, state)
		})
	}
}

func checkBounceIntoEndedRun(t *testing.T, state string) {
	t.Helper()
	f, tr := endedBounce(t, state, "QA Failed")
	ctx := context.Background()

	f.b.sweep(ctx)

	starts := f.started()
	if len(starts) != 1 || !slices.Equal(starts[0].Tickets, []string{"DEV-50"}) {
		t.Fatalf("starts = %+v, want one run of DEV-50", starts)
	}
	latest, err := f.st.LatestRun(ctx)
	if err != nil || latest.ID <= f.ended.ID {
		t.Fatalf("latest run = %+v, %v; want a new run", latest, err)
	}
	to := itoa(latest.ID)
	if len(tr.comments) != 1 || !strings.Contains(tr.comments[0], "run "+to) {
		t.Errorf("tracker comments = %q, want one naming run %s", tr.comments, to)
	}
	checkBouncedTo(t, f.b, f.ended.ID, "run "+to)
	taken, err := f.st.TakeResume(ctx, latest.ID, "DEV-50")
	if err != nil || taken.Round != 1 || taken.PR != 50 || !strings.Contains(taken.Note, "in dollars") {
		t.Errorf("the new run's resume = %+v, %v; want round 1 of #50 with Tess's comment", taken, err)
	}
	// Home goes on showing it while the new run builds it.
	checkBouncedTo(t, f.b, f.ended.ID, "run "+to)
	f.b.sweep(ctx)
	if len(f.started()) != 1 {
		t.Errorf("a second sweep started %d runs, want none more", len(f.started())-1)
	}
}

// checkBouncedTo checks DEV-50's bounce from run from names where it went,
// on its timeline there and, while no run has taken it, on Home.
func checkBouncedTo(t *testing.T, b *backend, from int64, where string) {
	t.Helper()
	ctx := context.Background()
	steps, err := b.TicketTimeline(ctx, api.RunRef(from), "DEV-50")
	if err != nil {
		t.Fatal(err)
	}
	if !hasStep(steps, "Sent back by QA", where) {
		t.Errorf("timeline = %+v, want the bounce naming %s", steps, where)
	}
	h, err := b.Home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range h.Epics {
		for _, it := range e.NeedsMe.Items {
			if it.Kind == api.NeedQA && it.Ticket == "DEV-50" {
				if !strings.Contains(it.Text, where) {
					t.Errorf("Home's QA item = %+v, want it naming %s", it, where)
				}
				return
			}
		}
	}
	t.Errorf("Home has no QA item for DEV-50: %+v", h.Epics)
}

// A ticket QA sends back whose run is still running is built again by
// that run: it is marked resumed there, which the run lists again at its
// next read of the tracker, and no other run starts.
func TestABounceIntoARunningRunIsBuiltByThatRun(t *testing.T) {
	t.Parallel()
	f, tr := endedBounce(t, store.RunRunning, "QA Failed")
	ctx := context.Background()

	f.b.sweep(ctx)

	if len(f.started()) != 0 {
		t.Errorf("starts = %+v, want none: run %d builds it", f.started(), f.ended.ID)
	}
	tk, err := f.st.GetTicket(ctx, f.ended.ID, "DEV-50")
	if err != nil || tk.State != scheduler.StateResumed || tk.Waits != scheduler.WaitResumeApplied {
		t.Errorf("DEV-50 = %+v, %v; want resumed in its running run", tk, err)
	}
	if !slices.Equal(tr.moves, []string{"DEV-50 to Todo"}) {
		t.Errorf("tracker moves = %q, want DEV-50 back to Todo", tr.moves)
	}
	checkBouncedTo(t, f.b, f.ended.ID, "run "+itoa(f.ended.ID))
}

// A tester who moves a ticket afm built and merged to To Do rather than
// QA Failed sends it back all the same: it is the same bounce, not new
// work. One afm itself sent back to To Do, as when a requirement changed,
// is not.
func TestADoneTicketMovedToToDoIsTheSameBounce(t *testing.T) {
	t.Parallel()
	f, _ := endedBounce(t, store.RunFinished, "Todo")
	ctx := context.Background()
	f.b.sweep(ctx)
	rs, err := f.st.ListResumes(ctx, "DEV-50")
	if err != nil || len(rs) != 1 || rs[0].Round != 1 || !strings.Contains(rs[0].Note, "in dollars") {
		t.Fatalf("resumes = %+v, %v; want Tess's bounce, round 1", rs, err)
	}
	if len(f.started()) != 1 {
		t.Errorf("starts = %+v, want the bounce built again", f.started())
	}

	f, tr := endedBounce(t, store.RunFinished, "Todo")
	if _, err := f.st.RequestResume(ctx, store.Resume{RunID: f.ended.ID, TicketKey: "DEV-50", By: "ana",
		Reason: "requirements it carries changed in PRD v2", PR: 50}); err != nil {
		t.Fatal(err)
	}
	f.b.sweep(ctx)
	if rs, _ := f.st.ListResumes(ctx, "DEV-50"); len(rs) != 1 || len(tr.moves) != 0 || len(f.started()) != 0 {
		t.Errorf("resumes %+v, moves %q, starts %d; want afm's own send-back left alone", rs, tr.moves, len(f.started()))
	}
}

// A person's resume of a ticket the run held, taken by that run before it
// merged the ticket, does not hide a later move to To Do: that is still
// QA's bounce.
func TestADoneTicketResumedBeforeItMergedMovedToToDoIsABounce(t *testing.T) {
	t.Parallel()
	f, _ := endedBounce(t, store.RunFinished, "Todo")
	ctx := context.Background()
	if _, err := f.st.RequestResume(ctx, store.Resume{RunID: f.ended.ID, TicketKey: "DEV-50", By: "ana",
		Reason: "the check command was wrong"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.TakeResume(ctx, f.ended.ID, "DEV-50"); err != nil {
		t.Fatal(err)
	}
	f.b.sweep(ctx)
	rs, err := f.st.ListResumes(ctx, "DEV-50")
	if err != nil || len(rs) != 2 || rs[1].Round != 1 || !strings.Contains(rs[1].Note, "in dollars") {
		t.Fatalf("resumes = %+v, %v; want ana's resume, then Tess's bounce round 1", rs, err)
	}
	if len(f.started()) != 1 {
		t.Errorf("starts = %+v, want the bounce built again", f.started())
	}
}
