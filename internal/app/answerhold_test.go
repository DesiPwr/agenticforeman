package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stoppedOnHolds is a run as it stopped: DEV-138 held for decision d and
// DEV-140 done, the run ended with end, and the fixture's running run
// finished so no running run applies the answer.
func stoppedOnHolds(t *testing.T, f *backendFixture, end string) (store.Run, store.PersonDecision) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	r, err := f.st.CreateRun(ctx, store.Run{Epic: "Next", StartedBy: "n", State: store.RunStopped, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, r.ID, `{"Project":"Next","GitHubRepo":"o/r"}`); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{
		{RunID: r.ID, Key: "DEV-138", State: scheduler.StateHeld, Branch: "afm/dev-138", PR: 12},
		{RunID: r.ID, Key: "DEV-140", State: scheduler.StateDone, Branch: "afm/dev-140", PR: 13},
	} {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	d := fileRun44(t, f.st, r.ID)
	if err := f.b.event(ctx, r.ID, api.EventRunEnded, "run", end); err != nil {
		t.Fatal(err)
	}
	return r, d
}

// A run that ended only because every ticket it left was
// held for a decision continues by itself once one is answered, so it
// applies the answer and resumes the ticket; the reply says so.
func TestAnsweringContinuesARunStoppedOnHeldTickets(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := newStarts(f.st)
	f.b.start = s.start
	r, d := stoppedOnHolds(t, f, "stopped: 1 of 2 planned tickets not done: every remaining ticket is held (DEV-138)")

	got, err := f.b.AnswerDecision(context.Background(), d.ID, api.AnswerOptions{Option: "1", Note: "keep it small", By: "Naresh"})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	select {
	case id := <-s.runs:
		if id != r.ID {
			t.Fatalf("run %d built, want run %d continued", id, r.ID)
		}
	case <-time.After(waitLimit):
		t.Fatalf("run %d was not continued", r.ID)
	}
	if all := s.all(); len(all) != 1 || all[0].Continue != r.ID {
		t.Errorf("starts = %+v, want run %d continued", all, r.ID)
	}
	want := fmt.Sprintf("Run %d had stopped with nothing left to build but held tickets, so afm continues it and applies the answer now. "+
		"DEV-138 goes back in the queue with your answer as its builder's note.", r.ID)
	if got.Applies != want {
		t.Errorf("Applies = %q, want %q", got.Applies, want)
	}
}

// A run that stopped for any other reason, such as a person stopping it,
// is left stopped, and the reply says the ticket stays held and why.
func TestAnsweringLeavesARunStoppedForAnotherReason(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := newStarts(f.st)
	f.b.start = s.start
	r, d := stoppedOnHolds(t, f, "stopped: run stopped: context canceled")

	got, err := f.b.AnswerDecision(context.Background(), d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if all := s.all(); len(all) != 0 {
		t.Errorf("starts = %+v, want none", all)
	}
	want := fmt.Sprintf("Run %d has ended, and no other run takes its decision: continue it with afm run --continue %d to apply it. DEV-138 stays held until then.", r.ID, r.ID)
	if got.Applies != want {
		t.Errorf("Applies = %q, want %q", got.Applies, want)
	}
}

// A ticket another open decision still holds is not resumed by this
// answer, and the reply names the decision it still waits for.
func TestAnsweringSaysATicketStillHeldByAnotherDecision(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	first := fileRun44(t, f.st, f.run.ID)
	other := fileRun44(t, f.st, f.run.ID)

	got, err := f.b.AnswerDecision(ctx, first.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("Run %d applies it now. DEV-138 stays held: it still waits for decision %d.", f.run.ID, other.ID)
	if got.Applies != want {
		t.Errorf("Applies = %q, want %q", got.Applies, want)
	}
}
