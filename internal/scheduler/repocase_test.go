package scheduler

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// caseRun is a run that holds its repo in lowercase
// while its ticket DEV-1 names it as GitHub does. It returns the rig with
// DEV-1's answered request for an export ticket and the scheduler.
func caseRun(t *testing.T) (*rig, store.PersonDecision, *Scheduler) {
	t.Helper()
	ctx := context.Background()
	r, _, _, start := requestRig(t, "In Review")
	if err := r.store.SetRunRepos(ctx, r.runID, []store.RunRepo{{Repo: "globex-corp/globex-web"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateReview, Repo: "Globex-Corp/globex-web"}); err != nil {
		t.Fatal(err)
	}
	d := fileExportRequest(t, r)
	if _, err := decision.Answer(ctx, r.store, d.ID, "1", "", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	return r, d, start()
}

// A request about a ticket whose repo differs from the run's only in case
// is applied, once.
func TestATicketRequestIsAppliedWhateverTheCaseOfItsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, d, s := caseRun(t)
	l := newLoop()
	s.applyRequests(ctx, l)
	s.applyRequests(ctx, l)
	if got, _ := r.store.PersonDecisionByID(ctx, d.ID); got.AppliedAt.IsZero() {
		t.Fatal("the request is not applied")
	}
	if got, err := s.d.Tracker.Get(ctx, "DEV-2"); err != nil || got.Title != exportSummary {
		t.Errorf("DEV-2 = %+v (%v), want the export filed", got, err)
	}
	if _, err := s.d.Tracker.Get(ctx, "DEV-3"); err == nil {
		t.Error("DEV-3 exists: the request was applied twice")
	}
}

// An answer a person marked applied by hand is never applied by afm.
func TestARequestMarkedAppliedByHandIsNotApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, d, s := caseRun(t)
	if _, err := r.store.MarkPersonDecisionAppliedByHand(ctx, d.ID, "naresh", "filed it myself"); err != nil {
		t.Fatal(err)
	}
	s.applyRequests(ctx, newLoop())
	if _, err := s.d.Tracker.Get(ctx, "DEV-2"); err == nil {
		t.Error("DEV-2 exists: afm applied an answer marked applied by hand")
	}
}
