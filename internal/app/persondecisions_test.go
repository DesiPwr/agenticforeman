package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func fileRun44(t *testing.T, st *store.Store, runID int64) store.PersonDecision {
	t.Helper()
	d, err := decision.File(context.Background(), st, store.PersonDecision{
		RunID: runID, Asker: "architect", Question: "Add who did each step to DEV-137's frozen timeline contract?",
		Tickets: []string{"DEV-137", "DEV-138"}, Hold: []string{"DEV-138"},
		Options:     []string{"Add actor fields as contract v3", "Keep v2; DEV-138 drops who did each step"},
		Recommended: 1, Reason: "DEV-138's criteria need it",
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestBackendOpenDecisionsAndAnswer(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	d := fileRun44(t, f.st, f.run.ID)
	open, err := f.b.OpenDecisions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != d.ID || open[0].RunID != f.run.ID || open[0].Recommended != 1 ||
		!slices.Equal(open[0].Options, d.Options) || !slices.Equal(open[0].Hold, []string{"DEV-138"}) || open[0].State != "open" {
		t.Fatalf("open = %+v", open)
	}
	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", Note: "ship v3", By: "naresh"})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	if got.State != "answered" || got.Answer != 1 || got.AnsweredBy != "naresh" || got.AnsweredAt.IsZero() || got.Note != "ship v3" {
		t.Fatalf("answered = %+v", got)
	}
	if open, _ = f.b.OpenDecisions(ctx); len(open) != 0 {
		t.Fatalf("open after the answer = %+v", open)
	}
	if _, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "2", By: "pat"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("second answer err = %v, want ErrConflict", err)
	}
	if _, err := f.b.AnswerDecision(ctx, 999, api.AnswerOptions{Option: "1", By: "naresh"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown decision err = %v, want ErrNotFound", err)
	}
}

// One decision, and a ticket's, carry what afm did with the answer, from
// the decision_applied events of every run.
func TestBackendDecisionSaysWhatAfmDid(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	d := fileRun44(t, f.st, f.run.ID)
	if _, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "naresh"}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		fmt.Sprintf(`{"decision_id":%d,"ticket":"DEV-137","step":"contract","detail":"api.backend goes to v3."}`, d.ID),
		fmt.Sprintf(`{"decision_id":%d,"ticket":"DEV-138","step":"resumed","detail":"Resumed with the decision."}`, d.ID),
		`{"decision_id":999,"ticket":"DEV-138","step":"kept"}`,
	} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventDecisionApplied, Subject: "DEV-138", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.Decision(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "answered" || got.AnsweredBy != "naresh" || len(got.Applied) != 2 ||
		got.Applied[0].Ticket != "DEV-137" || got.Applied[0].Step != "contract" || got.Applied[0].Detail != "api.backend goes to v3." ||
		got.Applied[1].Step != "resumed" || got.Applied[1].RunID != f.run.ID || got.Applied[1].At.IsZero() {
		t.Fatalf("decision = %+v, want its two applied steps", got)
	}
	held, err := f.b.TicketDecisions(ctx, "DEV-138")
	if err != nil || len(held) != 1 || held[0].ID != d.ID || len(held[0].Applied) != 2 {
		t.Fatalf("DEV-138's decisions = %+v, %v", held, err)
	}
	if _, err := f.b.Decision(ctx, 999); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown decision err = %v, want ErrNotFound", err)
	}
}

func TestBackendAnswerNamingNoOptionIsInvalid(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	d := fileRun44(t, f.st, f.run.ID)
	if _, err := f.b.AnswerDecision(context.Background(), d.ID, api.AnswerOptions{Option: "5", By: "naresh"}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

type fakeComments map[string][]tracker.Comment

func (f fakeComments) Comments(_ context.Context, key string) ([]tracker.Comment, error) {
	return f[key], nil
}

// After its run ended, an answer given on the question ticket is still
// read, by the server's sweep.
func TestSweepReadsAnswersGivenInTheTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	d := fileRun44(t, f.st, f.run.ID)
	if err := f.st.SetPersonDecisionTicket(ctx, d.ID, "DEV-900", "", ""); err != nil {
		t.Fatal(err)
	}
	f.b.cfg.Answers = func() (tracker.CommentLister, error) {
		return fakeComments{"DEV-900": {{Author: "Pat", Body: "Answer: 2, keep it small"}}}, nil
	}
	f.b.sweep(ctx)
	got, err := f.st.PersonDecisionByID(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.PersonDecisionAnswered || got.Answer != 2 || got.AnsweredBy != "Pat" || got.Note != "keep it small" {
		t.Fatalf("decision = %+v, want Pat's answer from the tracker", got)
	}
}

func TestCommentListerNeedsATrackerThatReadsComments(t *testing.T) {
	t.Parallel()
	if _, err := commentLister(nil, errors.New("no key")); err == nil || err.Error() != "no key" {
		t.Errorf("err = %v, want the open error", err)
	}
	if _, err := commentLister(noComments{}, nil); !errors.Is(err, errNoComments) {
		t.Errorf("err = %v, want errNoComments", err)
	}
}

// noComments is a tracker that cannot read comments.
type noComments struct{ orgTracker }

// Open decisions come first in the inbox, from any run, each with its
// question and options; a ticket held for one says which.
func TestBackendInboxListsOpenDecisionsFirst(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	d := fileRun44(t, f.st, f.run.ID)
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-138", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	plannedRun(t, f.st, "Next")
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 2 {
		t.Fatalf("inbox = %+v", items)
	}
	first := items[0]
	if first.Kind != "decision" || first.Decision != d.ID || first.RunID != f.run.ID || first.Subject != "architect" ||
		!slices.Equal(first.Options, d.Options) || !strings.Contains(first.Text, "Add who did each step") ||
		!strings.Contains(first.Text, "1. Add actor fields as contract v3 (recommended: DEV-138's criteria need it)") || !strings.Contains(first.Text, "afm decide") {
		t.Fatalf("first item = %+v, want the open decision", first)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == "held" && it.Ticket == "DEV-138" })
	if i < 0 || items[i].Decision != d.ID || !strings.HasPrefix(items[i].Reason, "waiting for your decision 1:") {
		t.Fatalf("held item = %+v, want it to name the decision", items)
	}
}

// The answer says which run applies it: the run that raised it while it
// runs, or, once that run has ended, how to continue it.
func TestBackendAnswerSaysWhichRunAppliesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name  string
		state string
		want  string
	}{
		{name: "its run is running", state: store.RunRunning,
			want: "Run %d applies it now. DEV-138 goes back in the queue with your answer as its builder's note."},
		{name: "its run has ended", state: store.RunFinished,
			want: "Run %[1]d has ended, and no other run takes its decision: continue it with afm run --continue %[1]d to apply it. DEV-138 stays held until then."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBackendFixture(t)
			d := fileRun44(t, f.st, f.run.ID)
			if err := f.st.SetRunState(ctx, f.run.ID, tt.state); err != nil {
				t.Fatal(err)
			}
			got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
			if err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf(tt.want, f.run.ID); got.Applies != want {
				t.Errorf("Applies = %q, want %q", got.Applies, want)
			}
		})
	}
}

// A decision of an ended run is applied by a running run that holds its
// ticket, in the ticket's repo, not one that shares only the repo of the
// run it was filed in.
func TestBackendAnswerNamesTheRunInTheTicketsRepo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	filed, err := f.st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunFinished, Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunRepos(ctx, filed.ID, []store.RunRepo{{Repo: "o/api"}, {Repo: "o/web"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: filed.ID, Key: "XY-1", State: "held", Repo: "o/web"}); err != nil {
		t.Fatal(err)
	}
	d, err := f.st.FilePersonDecision(ctx, store.PersonDecision{RunID: filed.ID, Asker: "architect", Question: "Which way?",
		Tickets: []string{"XY-1"}, Hold: []string{"XY-1"}, Options: []string{"this", "that"}, Recommended: 1, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"o/api", "o/web"} {
		r, err := f.st.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "n", State: store.RunRunning, Repo: repo})
		if err != nil {
			t.Fatal(err)
		}
		// Both runs list XY-1; only the o/web run holds its repo.
		if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "XY-1", State: "held", Repo: repo}); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := f.st.ListRuns(ctx, store.RunRunning)
	if err != nil {
		t.Fatal(err)
	}
	web := runs[len(runs)-1]
	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("Run %d applies it now. XY-1 goes back in the queue with your answer as its builder's note.", web.ID); got.Applies != want {
		t.Errorf("Applies = %q, want %q (the o/web run)", got.Applies, want)
	}
}

// A decision of an ended run is left to that run by another run running
// in the same repo that does not hold its ticket: the answer says the run
// ended and how to continue it. A running run that holds the
// ticket applies it.
func TestBackendAnswerToAnEndedRunsDecision(t *testing.T) {
	t.Parallel()
	for _, holds := range []bool{false, true} {
		t.Run(fmt.Sprintf("holds %v", holds), func(t *testing.T) {
			t.Parallel()
			answerEndedRunsDecision(t, holds)
		})
	}
}

// answerEndedRunsDecision answers a stopped run's decision with another run
// running in its repo, holding the decision's ticket or not.
func answerEndedRunsDecision(t *testing.T, holds bool) {
	t.Helper()
	ctx := context.Background()
	f := newBackendFixture(t)
	d := fileRun44(t, f.st, f.run.ID)
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	next, err := f.st.CreateRun(ctx, store.Run{Epic: "Next", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"DEV-1"}
	want := fmt.Sprintf("Run %[1]d has ended, and no other run takes its decision: continue it with afm run --continue %[1]d to apply it. "+
		"DEV-138 stays held until then.", f.run.ID)
	if holds {
		keys = append(keys, "DEV-138")
		want = fmt.Sprintf("Run %d applies it now. DEV-138 goes back in the queue with your answer as its builder's note.", next.ID)
	}
	for _, key := range keys {
		if err := f.st.SaveTicket(ctx, store.Ticket{RunID: next.ID, Key: key, State: "building"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Applies != want {
		t.Errorf("Applies = %q, want %q", got.Applies, want)
	}
}

// With two runs both running, a decision raised by one is applied by
// that one, and the answer names it.
func TestBackendAnswerNamesTheRunningRunThatRaisedIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newBackendFixture(t)
	raiser, err := f.st.CreateRun(ctx, store.Run{Epic: "Raiser", StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	d := fileRun44(t, f.st, raiser.ID)
	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("Run %d applies it now. DEV-138 goes back in the queue with your answer as its builder's note.", raiser.ID); got.Applies != want {
		t.Errorf("Applies = %q, want %q (not run %d beside it)", got.Applies, want, f.run.ID)
	}
}
