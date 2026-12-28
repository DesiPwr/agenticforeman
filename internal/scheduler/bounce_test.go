package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// bouncedBefore records DEV-1 as done in an earlier run, then sent back by
// a tester with note as their comments, as the sweep leaves it.
func bouncedBefore(t *testing.T, r *rig, session, note string) {
	t.Helper()
	ctx := context.Background()
	done, err := r.store.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "test", State: "finished"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: done.ID, TicketKey: "DEV-1", By: "Tess", Note: note,
		Reason: "a tester moved it to QA Failed", Session: session, Round: 1, PR: 50}); err != nil {
		t.Fatal(err)
	}
}

// checkBounced checks DEV-1 was built on a new branch from the base and its
// new pull request names the one QA sent back.
func checkBounced(t *testing.T, r *rig) {
	t.Helper()
	if got := r.sandboxes.madeAgain(); len(got) != 1 || got[0] != "DEV-1 -qa1" {
		t.Errorf("worktrees made again = %q, want DEV-1 on a -qa1 branch", got)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || !strings.HasSuffix(tk.Branch, "-qa1") {
		t.Errorf("DEV-1 = %+v, want done from a -qa1 branch", tk)
	}
	if w := r.shipper.work("DEV-1"); w.Follows != 50 {
		t.Errorf("published work follows #%d, want #50", w.Follows)
	}
	if b := resumedEvent(t, r); b.Round != 1 || b.PR != 50 || b.By != "Tess" {
		t.Errorf("resumed event = %+v, want round 1 of #50 from Tess", b)
	}
}

// A ticket QA sent back with comments resumes its builder's session, even
// though its worktree went with the merge, with the comments as its prompt.
func TestABounceResumesTheBuilderWithTheTestersComments(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	bouncedBefore(t, r, "sess-old", "Tess: the login button does nothing on Safari")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 || len(r.builder.resumes) == 0 {
		t.Fatalf("starts %d, resumes %d; want the old session resumed", len(r.builder.starts), len(r.builder.resumes))
	}
	first := r.builder.resumes[0]
	if first.SessionID != "sess-old" {
		t.Errorf("resumed session %q, want sess-old", first.SessionID)
	}
	for _, want := range []string{"QA", "the login button does nothing on Safari", "#50", "The earlier merged change did not satisfy"} {
		if !strings.Contains(first.Prompt, want) {
			t.Errorf("first prompt lacks %q:\n%s", want, first.Prompt)
		}
	}
	checkBounced(t, r)
}

// A ticket QA sent back with no comments and no recorded session gets a new
// builder from the merged code, told the tester left no comments.
func TestABounceWithNoCommentsStartsANewBuilder(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	bouncedBefore(t, r, "", "")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("%d builders started, want one", len(r.builder.starts))
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"QA", "no comments", "#50"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	checkBounced(t, r)
}

// A bounced build that stalls and is retried keeps the bounce: the new
// builder has the tester's comments, works on the -qa1 branch, and the pull
// request still names the one QA sent back.
func TestABouncedBuildThatStallsIsRetriedWithTheBounce(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallRetry)
	bouncedBefore(t, r, "", "Tess: the login button does nothing on Safari")
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 2 {
		t.Fatalf("%d builders started, want the first and the retry", len(r.builder.starts))
	}
	if brief := r.builder.starts[1].Brief; !strings.Contains(brief, "login button does nothing") || !strings.Contains(brief, "#50") {
		t.Errorf("retry brief lacks the tester's comments:\n%s", brief)
	}
	if got := r.sandboxes.madeAgain(); len(got) != 2 || got[1] != "DEV-1 -qa1" {
		t.Errorf("worktrees made again = %q, want the retry on the -qa1 branch too", got)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || !strings.HasSuffix(tk.Branch, "-qa1") {
		t.Errorf("DEV-1 = %+v, want done from a -qa1 branch", tk)
	}
	if w := r.shipper.work("DEV-1"); w.Follows != 50 {
		t.Errorf("published work follows #%d, want #50", w.Follows)
	}
	resumedEvent(t, r) // one, from the first build
}

// bouncedInTwoRepoRun records DEV-1 as done in o/web in an earlier run that
// held o/api first and o/web, then sent back by a tester, and makes the
// rig's run a run of repo.
func bouncedInTwoRepoRun(t *testing.T, r *rig, repo string) {
	t.Helper()
	ctx := context.Background()
	done, err := r.store.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "finished", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetRunRepos(ctx, done.ID, []store.RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: done.ID, Key: "DEV-1", State: StateDone, Repo: "o/web", PR: 50}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: done.ID, TicketKey: "DEV-1", By: "Tess",
		Reason: "a tester moved it to QA Failed", Round: 1, PR: 50}); err != nil {
		t.Fatal(err)
	}
	cur, err := r.store.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	r.runID = cur.ID
}

// A bounce is found by the ticket's repo, not the repo of the run it was
// filed in: an o/web ticket sent back from a run whose first repo is o/api
// is built again by a later o/web run, and left by an o/api run.
func TestABounceIsFoundByTheTicketsRepo(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	bouncedInTwoRepoRun(t, r, "o/web")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkBounced(t, r)

	api := newRig(t, "DEV-1")
	bouncedInTwoRepoRun(t, api, "o/api")
	if err := finish(t, runAsync(context.Background(), api.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := api.sandboxes.madeAgain(); len(got) != 0 {
		t.Errorf("an o/api run made worktrees again %q, want none: the bounce is o/web's", got)
	}
}

// A bounce whose worktree cannot be made stays in the queue for a later
// run, rather than being used up by a build that never started.
func TestABounceWhoseSandboxFailsIsNotTaken(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.sandboxes.createErr = errors.New("stack failed its health check")
	bouncedBefore(t, r, "", "Tess: still broken")
	_ = finish(t, runAsync(context.Background(), r.scheduler(t, 1)))
	rs, err := r.store.ListResumes(context.Background(), "DEV-1")
	if err != nil || len(rs) != 1 {
		t.Fatalf("resumes = %+v, %v; want one", rs, err)
	}
	if rs[0].TakenBy != 0 {
		t.Errorf("bounce taken by run %d, want it left for a later run", rs[0].TakenBy)
	}
}

// A session that cannot be resumed (the runtime lost it) gives way to a new
// builder rather than stalling the ticket.
func TestABounceWhoseSessionIsGoneStartsANewBuilder(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.builder.scripts["DEV-1"] = []turn{{err: errors.New("no conversation found with session ID sess-old")}}
	bouncedBefore(t, r, "sess-old", "Tess: still broken")
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 || !strings.Contains(r.builder.starts[0].Brief, "still broken") {
		t.Fatalf("starts = %+v, want one new builder with the comments", r.builder.starts)
	}
	checkBounced(t, r)
}

// A ticket this run merged and QA sent back while the run goes on is built
// again by the run itself: the sweep marks it resumed, as it
// moves the tracker back to ready, and the run's next read lists it, on a
// new -qa1 branch from the base with a new pull request after #50.
func TestABounceIntoTheRunningRunThatMergedItIsBuiltAgain(t *testing.T) {
	t.Parallel()
	r := heldWithPR(t)
	r.tracker.state["DEV-1"] = "Done"
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-1", State: StateDone, Branch: "afm/dev-1", PR: 50, Attempts: 1}, "sess-DEV-1")
	r.shipper.published["DEV-1"] = 51
	done := restarted(t, r, nil)
	ctx := context.Background()
	if _, err := r.store.RequestResume(ctx, store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "Tess", Note: "Tess: still broken",
		Reason: "a tester moved it to QA Failed", Session: "sess-DEV-1", Round: 1, PR: 50}); err != nil {
		t.Fatal(err)
	}
	tk := r.ticket(t, "DEV-1")
	tk.State, tk.Waits = StateResumed, WaitResumeApplied
	if err := r.store.SaveTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if err := r.tracker.MoveTo(ctx, "DEV-1", "Todo"); err != nil {
		t.Fatal(err)
	}
	waitForTicket(t, r, "DEV-1", StateReview, "")
	if got := r.sandboxes.madeAgain(); len(got) != 1 || got[0] != "DEV-1 -qa1" {
		t.Errorf("worktrees made again = %q, want DEV-1 on a -qa1 branch", got)
	}
	if tk := r.ticket(t, "DEV-1"); tk.PR != 51 || !strings.HasSuffix(tk.Branch, "-qa1") {
		t.Errorf("DEV-1 = PR %d on %q, want a new pull request on a -qa1 branch", tk.PR, tk.Branch)
	}
	if w := r.shipper.work("DEV-1"); w.Follows != 50 {
		t.Errorf("published work follows #%d, want #50", w.Follows)
	}
	if b := resumedEvent(t, r); b.Round != 1 || b.PR != 50 || b.By != "Tess" {
		t.Errorf("resumed event = %+v, want round 1 of #50 from Tess", b)
	}
	r.personMerges(t, "DEV-1")
	r.personMerges(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A QA rework afm found when the ticket was planned, merged outside afm,
// is filed on the planned run itself with no pull request: its new builder
// gets the tester's comments and is not told of a pull request #0.
func TestAQAReworkPlannedByNameBriefsTheTestersComments(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	if _, err := r.store.RequestResume(context.Background(), store.Resume{RunID: r.runID, TicketKey: "DEV-1", By: "Tess",
		Note: "Tess: FND-XY-4133-001: AC-08 failed", Reason: "a tester moved it to QA Failed", Round: 1}); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Fatalf("%d builders started, want one", len(r.builder.starts))
	}
	brief := r.builder.starts[0].Brief
	for _, want := range []string{"QA sent this ticket back", "FND-XY-4133-001: AC-08 failed", "already has the merged work",
		"The earlier merged change did not satisfy"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "#0") {
		t.Errorf("brief names pull request #0:\n%s", brief)
	}
	if got := r.sandboxes.madeAgain(); len(got) != 1 || got[0] != "DEV-1 -qa1" {
		t.Errorf("worktrees made again = %q, want DEV-1 on a -qa1 branch", got)
	}
}
