package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket held on an open decision was resumed, the resume said it was
// back in To Do, and the open decision held it for two hours. Refusing
// such a resume broke the UI's Resume. Now a resume the person confirms
// answers the decision as applied, with a note naming the resume and the
// person's note, says which decision it answered, and the decision leaves
// the inbox. One not confirmed is refused, naming the decision, and
// changes nothing.
func TestResumeOfATicketHeldOnAnOpenDecisionAnswersTheDecision(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	d, err := decision.File(ctx, f.st, store.PersonDecision{RunID: f.run.ID, Asker: "architect",
		Question: "Add the pack's MCP server for DEV-31?", Tickets: []string{"DEV-31"}, Hold: []string{"DEV-31"},
		Options: []string{"Add it and retry", "Build without it"}, Recommended: 2, Reason: "its criteria need it"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: "the pack is fixed", By: "ana"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "decision 1") {
		t.Errorf("Resume unconfirmed: err = %v, want a conflict naming decision 1", err)
	}
	unchangedByRefusal(t, f, q)

	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: "the pack is fixed", By: "ana", Confirm: true})
	if err != nil {
		t.Fatalf("Resume confirmed: %v", err)
	}
	if got.Status != "Todo" || len(q.moves) != 1 {
		t.Errorf("Resume = %+v, moves %v; want DEV-31 back in Todo", got, q.moves)
	}
	if !strings.Contains(got.Answered, "decision 1") || !strings.Contains(got.Answered, "Build without it") {
		t.Errorf("Resume.Answered = %q, want it to name decision 1 and the option taken", got.Answered)
	}
	answeredAsApplied(t, f, d.ID)
}

// answeredAsApplied checks decision id was answered as applied by ana's
// resume, holds DEV-31 no more and left the inbox.
func answeredAsApplied(t *testing.T, f *backendFixture, id int64) {
	t.Helper()
	ctx := context.Background()
	d, err := f.st.PersonDecisionByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != store.PersonDecisionAnswered || d.AnsweredBy != "ana" || d.AppliedAt.IsZero() || d.AppliedBy != "ana" {
		t.Errorf("decision = %s by %q, applied %v by %q; want answered and applied by ana", d.State, d.AnsweredBy, d.AppliedAt, d.AppliedBy)
	}
	for _, note := range []string{d.Note, d.AppliedNote} {
		if !strings.Contains(note, "resum") || !strings.Contains(note, "DEV-31") || !strings.Contains(note, "the pack is fixed") {
			t.Errorf("decision note %q, want it to name the resume of DEV-31 and ana's note", note)
		}
	}
	open, err := f.st.RepoOpenPersonDecisions(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if held, ok := decision.Holding(open, "DEV-31"); ok {
		t.Errorf("DEV-31 still waits on decision %d after its resume", held.ID)
	}
	inbox, err := f.b.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, pd := range inbox {
		if pd.ID == id {
			t.Errorf("decision %d is still in the inbox after the resume answered it", id)
		}
	}
}

// unchangedByRefusal checks a refused resume left DEV-31 held, the tracker
// untouched and no resume kept.
func unchangedByRefusal(t *testing.T, f *backendFixture, q *fakeQueue) {
	t.Helper()
	ctx := context.Background()
	if len(q.moves) != 0 || len(q.comments) != 0 {
		t.Errorf("a refused resume moved %v and commented %v", q.moves, q.comments)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31"); tk.State != scheduler.StateHeld {
		t.Errorf("DEV-31 = %s after a refused resume, want still held", tk.State)
	}
	if rs, err := f.st.ListResumes(ctx, "DEV-31"); err != nil || len(rs) != 0 {
		t.Errorf("resumes = %+v, %v; a refused resume keeps none", rs, err)
	}
}
