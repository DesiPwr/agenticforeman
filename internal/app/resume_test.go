package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeQueue is a tracker that records the moves and comments a resume makes.
type fakeQueue struct {
	mu       sync.Mutex
	moves    []string
	comments []string
	err      error
	// onMove, when set, is called as each move starts, before err applies.
	onMove func(key string)
}

func (q *fakeQueue) MoveTo(_ context.Context, key, target string) error {
	if q.onMove != nil {
		q.onMove(key)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	q.moves = append(q.moves, key+" "+target)
	return nil
}

func (q *fakeQueue) Comment(_ context.Context, key, body string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.comments = append(q.comments, key+": "+body)
	return nil
}

func resumeFixture(t *testing.T) (*backendFixture, *fakeQueue) {
	t.Helper()
	f := newBackendFixture(t)
	q := &fakeQueue{}
	f.b.cfg.Queue = func() (ticketQueue, error) { return q, nil }
	return f, q
}

// stallHeld records DEV-31 as stalled and then held for a person, its work
// kept, with the builder session it had.
func stallHeld(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-31", State: scheduler.StateHeld, Branch: "afm/dev-31", PR: 10}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveSession(ctx, store.Session{ID: "sess-31", RunID: f.run.ID, TicketKey: "DEV-31", Role: "builder"}); err != nil {
		t.Fatal(err)
	}
	body := `{"reason":"CI failed","ref":"refs/afm/recovery/dev-31/5","kept":"worktree /wt/dev-31","decision":"it stalled again after a retry"}`
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStallHeld, Subject: "DEV-31", Body: body}); err != nil {
		t.Fatal(err)
	}
}

func TestResumePutsAHeldTicketBackInTheQueueWithItsNote(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: "the base is fixed; push again", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	want := api.ResumeResult{Ticket: "DEV-31", RunID: f.run.ID, By: "ana", Note: "the base is fixed; push again",
		Reason: "it stalled again after a retry", Session: "sess-31", Status: "Todo"}
	if got != want {
		t.Errorf("Resume = %+v, want %+v", got, want)
	}
	if len(q.moves) != 1 || q.moves[0] != "DEV-31 Todo" {
		t.Errorf("tracker moves = %v, want DEV-31 to Todo", q.moves)
	}
	if len(q.comments) != 1 || !strings.Contains(q.comments[0], "the base is fixed") || !strings.Contains(q.comments[0], "ana") {
		t.Errorf("tracker comments = %v, want ana's note", q.comments)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31"); tk.State != scheduler.StateResumed || tk.PR != 10 {
		t.Errorf("DEV-31 = %+v, want resumed with its pull request kept", tk)
	}
	// The next run of the repo takes it.
	next, err := f.st.CreateRun(ctx, store.Run{Epic: "AgenticForeman 0.1", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	taken, err := f.st.TakeResume(ctx, next.ID, "DEV-31")
	if err != nil || taken.By != "ana" || taken.Session != "sess-31" || taken.Ref != "refs/afm/recovery/dev-31/5" {
		t.Errorf("TakeResume = %+v, %v; want ana's resume into sess-31 from the recovery ref", taken, err)
	}
	// The held run's timeline shows who asked, and the note.
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-31", EventResumeAsked)
	if err != nil || len(evs) != 1 {
		t.Fatalf("resume events = %v, %v; want one", evs, err)
	}
	var b map[string]any
	if err := json.Unmarshal([]byte(evs[0].Body), &b); err != nil || b["by"] != "ana" || b["note"] != "the base is fixed; push again" {
		t.Errorf("resume event body = %s, want who and the note", evs[0].Body)
	}
}

func TestResumeOfATicketThatStillWaitsNeedsAConfirmation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, f *backendFixture)
		waits string
	}{
		{"another ticket", func(t *testing.T, f *backendFixture) {
			t.Helper()
			if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: scheduler.EventMergeWaiting,
				Subject: "DEV-31", Body: `{"wait":"waiting for DEV-28 to merge"}`}); err != nil {
				t.Fatal(err)
			}
		}, "waiting for DEV-28 to merge"},
		{"a person", func(t *testing.T, f *backendFixture) {
			t.Helper()
			if _, err := f.st.SendMessage(context.Background(), store.Message{RunID: f.run.ID, From: "builder-DEV-31", To: operator,
				Kind: store.KindQuestion, Body: "Which table holds refunds?"}); err != nil {
				t.Fatal(err)
			}
		}, "waiting for a person to answer: Which table holds refunds?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkWaiting(t, tt.setup, tt.waits) })
	}
}

// checkWaiting holds DEV-31 waiting as setup leaves it, and checks the
// ticket names what it waits for and a resume needs confirming.
func checkWaiting(t *testing.T, setup func(*testing.T, *backendFixture), waits string) {
	t.Helper()
	f, q := resumeFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-31", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	setup(t, f)
	tk, err := f.b.Ticket(ctx, api.Latest, "DEV-31")
	if err != nil || tk.WaitsFor != waits {
		t.Errorf("Ticket waits for %q (%v), want %q", tk.WaitsFor, err, waits)
	}
	_, err = f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), waits) {
		t.Errorf("Resume unconfirmed: err = %v, want a conflict naming %q", err, waits)
	}
	if len(q.moves) != 0 {
		t.Errorf("an unconfirmed resume moved %v", q.moves)
	}
	got, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana", Confirm: true})
	if err != nil || got.Waits != waits {
		t.Errorf("Resume confirmed = %+v, %v; want it to record what it waits for", got, err)
	}
}

func TestResumeRefusesATicketThatIsNotHeld(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	ctx := context.Background()
	_, err := f.b.Resume(ctx, api.RunRef(f.run.ID), "DEV-28", api.ResumeOptions{By: "ana"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "review") {
		t.Errorf("Resume of a ticket in review: err = %v, want a conflict saying it is in review", err)
	}
	if _, err := f.b.Resume(ctx, api.Latest, "DEV-99", api.ResumeOptions{By: "ana"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("Resume of an unknown ticket: err = %v, want not found", err)
	}
	q.err = errors.New("tracker down")
	stallHeld(t, f)
	if _, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{By: "ana"}); err == nil {
		t.Error("Resume with the tracker down = nil error, want one")
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31"); tk.State != scheduler.StateHeld {
		t.Errorf("DEV-31 = %s after a failed move, want still held", tk.State)
	}
}

// A resume in a running run says the run starts it at its next read of the
// tracker, not the wait the ticket last showed.
func TestResumeInARunningRunShowsItStartsAtTheNextRead(t *testing.T) {
	t.Parallel()
	f, _ := resumeFixture(t)
	stallHeld(t, f)
	ctx := context.Background()
	tk, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31")
	tk.Waits = scheduler.WaitTracker
	if err := f.st.SaveTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.Resume(ctx, api.Latest, "DEV-31", api.ResumeOptions{Note: "push again", By: "ana"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTicket(ctx, f.run.ID, "DEV-31"); got.State != scheduler.StateResumed || got.Waits != scheduler.WaitResumeApplied {
		t.Errorf("DEV-31 = %s waiting %q, want resumed waiting %q", got.State, got.Waits, scheduler.WaitResumeApplied)
	}
}
