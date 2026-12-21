package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A decision filed a follow-up ticket for another repo, and it joined a run
// that built in only one repo. A follow-up for a repo the run does not hold stays in
// the tracker's ready state, out of the run, and its decision and its
// requester's timeline say which repo it needs; one for a repo the run
// holds joins as before.
func TestAFollowUpJoinsTheRunOnlyWhenTheRunHoldsItsRepo(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		repo  string
		joins bool
	}{
		"another repo":       {repo: "acme/deploy", joins: false},
		"the run's own repo": {repo: "acme/api", joins: true},
		"named by name only": {repo: "api", joins: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := runFollowUp(t, tc.repo, tc.joins)
			got, err := f.ft.Get(context.Background(), "DEV-2")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.Description, "Repo: "+tc.repo) {
				t.Errorf("DEV-2 description = %q, want its Repo: line", got.Description)
			}
			if tc.joins {
				f.checkJoined(t)
				return
			}
			f.checkOutside(t)
		})
	}
}

// followUp is a run that applied a follow-up request, decision d, which
// filed DEV-2.
type followUp struct {
	r  *rig
	j  *fakeJoiner
	s  *Scheduler
	ft *filingTracker
	d  int64
}

// runFollowUp runs a run holding acme/api in which a follow-up of DEV-1
// for repo is applied, until DEV-2 joins or its other-repo step is
// recorded, and then to its end.
func runFollowUp(t *testing.T, repo string, joins bool) followUp {
	t.Helper()
	ctx := context.Background()
	r, j, s := joinRig(t, "")
	s.cfg.Repos = []string{"acme/api"}
	ft := &filingTracker{fakeTracker: r.tracker}
	s.d.Tracker, s.d.Decisions = ft, r.store
	d, err := decision.FileRequest(ctx, r.store, r.runID, decision.Request{Ticket: "DEV-1", Summary: exportSummary,
		Description: "The cron's curl limit.", Criteria: []string{"It waits long enough"}, Repo: repo, ProposedBy: "qa"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	done := runAsync(ctx, s)
	started(t, r)
	waitFor(t, "DEV-2 to be filed", func() bool { return ft.stateOf("DEV-2") != "" })
	if joins {
		waitFor(t, "DEV-2 to join", func() bool { return joinedEvents(t, r)["DEV-2"] != "" })
	} else {
		waitFor(t, "the other-repo step", func() bool { return otherRepoStep(t, r, d.ID) != "" })
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return followUp{r: r, j: j, s: s, ft: ft, d: d.ID}
}

// checkJoined checks DEV-2 joined the run and built, as before.
func (f followUp) checkJoined(t *testing.T) {
	t.Helper()
	if st := f.r.ticket(t, "DEV-2").State; st != StateDone {
		t.Errorf("DEV-2 = %q, want it joined and built", st)
	}
	if step := otherRepoStep(t, f.r, f.d); step != "" {
		t.Errorf("other-repo step = %q, want none", step)
	}
}

// checkOutside checks DEV-2 stayed out of the run, in Todo, and the
// decision's step names the repo it needs.
func (f followUp) checkOutside(t *testing.T) {
	t.Helper()
	if ev := joinedEvents(t, f.r)["DEV-2"]; ev != "" || len(f.j.askedFor()) != 0 {
		t.Errorf("DEV-2 joined (%q), asked to join %v; want it out of the run", ev, f.j.askedFor())
	}
	// This run's query lists every ready ticket of the team, so it sees
	// DEV-2; it never builds it, and says which repo it needs.
	if tk, err := f.r.store.GetTicket(context.Background(), f.r.runID, "DEV-2"); err == nil &&
		(tk.State != StateHeld || !strings.Contains(tk.Waits, "acme/deploy")) {
		t.Errorf("the run lists DEV-2 %s: %q, want it unbuilt, naming acme/deploy", tk.State, tk.Waits)
	}
	if f.s.planNow().Planned("DEV-2") {
		t.Error("DEV-2 is in the run's plan, want it out of the run")
	}
	if st := f.ft.stateOf("DEV-2"); st != "Todo" {
		t.Errorf("DEV-2 tracker state = %q, want it left in Todo", st)
	}
	step := otherRepoStep(t, f.r, f.d)
	for _, want := range []string{"DEV-2", "acme/deploy", "does not hold", "Todo"} {
		if !strings.Contains(step, want) {
			t.Errorf("other-repo step = %q, want it to name %q", step, want)
		}
	}
}

// otherRepoStep is the detail of decision id's step saying its follow-up
// needs a repo the run does not hold, recorded on the requester DEV-1 so
// its timeline shows it; "" when none was recorded.
func otherRepoStep(t *testing.T, r *rig, id int64) string {
	t.Helper()
	evs, err := r.store.DecisionEvents(context.Background(), EventDecisionApplied, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		var b appliedBody
		if json.Unmarshal([]byte(e.Body), &b) == nil && b.Step == StepOtherRepo && b.Ticket == "DEV-1" {
			return b.Detail
		}
	}
	return ""
}

// A ticket added to the run whose Repo: line names a repo the run does not
// hold does not join it either, and says which repo it needs.
func TestAnAddedTicketForAnotherRepoDoesNotJoin(t *testing.T) {
	t.Parallel()
	r, j, s := joinRig(t, "")
	s.cfg.Repos = []string{"acme/api"}
	r.tracker.add(tracker.Ticket{Key: "OPS-7", Title: "Deploy it", Description: "Repo: acme/deploy\n\n" + criteria})
	addByHand(t, r, "OPS-7")
	done := runAsync(context.Background(), s)
	started(t, r)
	why := NotJoiningWaits("naresh", otherRepoWhy("acme/deploy", s.cfg.Repos, "Todo"))
	waitForTicket(t, r, "OPS-7", StateQueued, why)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(j.askedFor()) != 0 {
		t.Errorf("asked to join %v, want none", j.askedFor())
	}
	if !strings.Contains(why, "acme/deploy") {
		t.Errorf("why = %q, want it to name the repo", why)
	}
}
