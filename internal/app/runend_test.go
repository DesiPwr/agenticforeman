package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// withTickets saves tickets under run r, each "KEY=state".
func withTickets(t *testing.T, st *store.Store, r store.Run, tickets ...string) {
	t.Helper()
	for _, kv := range tickets {
		key, state, _ := strings.Cut(kv, "=")
		if err := st.SaveTicket(context.Background(), store.Ticket{RunID: r.ID, Key: key, State: state}); err != nil {
			t.Fatal(err)
		}
	}
}

// The plan savePlan writes builds DEV-28 and DEV-31; a run that ends with
// either not done has stopped, not finished, and says why.
func TestRunToEndStopsARunThatLeavesPlannedTicketsUndone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		tickets   []string
		wantState string
		wantWhy   []string
	}{
		{name: "all done", tickets: []string{"DEV-28=done", "DEV-31=done"}, wantState: store.RunFinished},
		{name: "one dropped", tickets: []string{"DEV-28=done", "DEV-31=closed"}, wantState: store.RunFinished},
		// A ticket closed in the tracker, or dropped with afm drop, no longer
		// keeps the run from finishing.
		{name: "one out of the run", tickets: []string{"DEV-28=done", "DEV-31=dropped"}, wantState: store.RunFinished},
		{name: "rest stalled", tickets: []string{"DEV-28=done", "DEV-31=stalled"}, wantState: store.RunStopped,
			wantWhy: []string{"1 of 2 planned tickets not done", "every remaining ticket is stalled", "DEV-31"}},
		{name: "held and never started", tickets: []string{"DEV-28=held"}, wantState: store.RunStopped,
			wantWhy: []string{"2 of 2 planned tickets not done", "1 held (DEV-28)", "1 not started (DEV-31)"}},
		{name: "a ticket outside the plan", tickets: []string{"DEV-28=done", "DEV-31=done", "DEV-40=held"}, wantState: store.RunStopped,
			wantWhy: []string{"1 of 3 planned tickets not done", "DEV-40"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, r := endingRun(t)
			savePlan(t, st, r)
			withTickets(t, st, r, tt.tickets...)
			err := runToEnd(context.Background(), st, r.ID, func(context.Context) error { return nil },
				&fakeReclaimer{}, time.Hour, slog.New(slog.DiscardHandler))
			if got, gerr := st.GetRun(context.Background(), r.ID); gerr != nil || got.State != tt.wantState {
				t.Fatalf("run state = %q, %v; want %s", got.State, gerr, tt.wantState)
			}
			checkEnd(t, err, tt.wantWhy)
		})
	}
}

// checkEnd checks runToEnd's error: nil when want is, else errUnfinished
// saying each of want.
func checkEnd(t *testing.T, err error, want []string) {
	t.Helper()
	if want == nil {
		if err != nil {
			t.Fatalf("runToEnd = %v, want finished", err)
		}
		return
	}
	if !errors.Is(err, errUnfinished) {
		t.Fatalf("runToEnd = %v, want it to say tickets are not done", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("runToEnd = %q, want it to say %q", err, w)
		}
	}
}

// An older afm marked a run finished with planned tickets not done; it can
// be continued, and its page and status say so.
func TestARunMarkedFinishedWithTicketsNotDoneCanBeContinued(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	s := newStarts(f.st)
	f.b.start = s.start
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetRunStart(ctx, f.run.ID, `{"Project":"AgenticForeman 0.1","GitHubRepo":"o/r"}`); err != nil {
		t.Fatal(err)
	}

	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Run.Continuable || !strings.Contains(st.Run.Ended, "not done") {
		t.Errorf("run = %+v, want it continuable and saying tickets are not done", st.Run)
	}
	for _, w := range []string{"Ended: ", "not done", "afm run --continue 2"} {
		if !strings.Contains(st.Text, w) {
			t.Errorf("status text = %q, want %q", st.Text, w)
		}
	}

	got, err := f.b.ContinueRun(ctx, api.RunRef(f.run.ID), api.ContinueOptions{})
	if err != nil {
		t.Fatalf("ContinueRun: %v", err)
	}
	if got.ID != f.run.ID || <-s.runs != f.run.ID {
		t.Errorf("continued run %d, want %d building again", got.ID, f.run.ID)
	}
}

// A run whose tickets are all done is finished: nothing to continue.
func TestAFinishedRunWithEveryTicketDoneIsNotContinuable(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	withTickets(t, f.st, f.run, "DEV-28=done", "DEV-29=done", "DEV-31=closed")
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if st.Run.Continuable || strings.Contains(st.Text, "--continue") {
		t.Errorf("status = %+v, want a finished run with nothing to continue", st)
	}
	if _, err := f.b.ContinueRun(ctx, api.RunRef(f.run.ID), api.ContinueOptions{}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("ContinueRun = %v, want a conflict", err)
	}
}

// A stopped run says why it stopped, from its end event, and how to
// continue it.
func TestAStoppedRunSaysWhyAndHowToContinue(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SetRunState(ctx, f.run.ID, store.RunStopped); err != nil {
		t.Fatal(err)
	}
	// It kept its options, as every run now does: one without them cannot
	// be continued.
	if err := f.st.SetRunStart(ctx, f.run.ID, `{"Project":"AgenticForeman 0.1","GitHubRepo":"o/r"}`); err != nil {
		t.Fatal(err)
	}
	if err := f.b.event(ctx, f.run.ID, api.EventRunEnded, "run", "stopped: weekly usage cap reached"); err != nil {
		t.Fatal(err)
	}
	st, err := f.b.RunStatus(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Run.Continuable || st.Run.Ended != "stopped: weekly usage cap reached" {
		t.Errorf("run = %+v, want it continuable, ended as its event says", st.Run)
	}
	if !strings.Contains(st.Text, "Ended: stopped: weekly usage cap reached") || !strings.Contains(st.Text, "afm run --continue 2") {
		t.Errorf("status text = %q, want why it ended and how to continue it", st.Text)
	}
}

// The start that builds a continued run takes a finished run with planned
// tickets not done, and refuses one with all done.
func TestContinuedRunTakesAFinishedRunWithTicketsNotDone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := endingRun(t)
	savePlan(t, st, r)
	if err := st.ApprovePlan(ctx, r.ID, "n"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunState(ctx, r.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	withTickets(t, st, r, "DEV-28=done", "DEV-31=held")
	got, _, err := continuedRun(ctx, st, cli.RunOptions{Continue: r.ID})
	if err != nil || got.State != store.RunRunning {
		t.Fatalf("continuedRun = %+v, %v; want it running again", got, err)
	}

	withTickets(t, st, r, "DEV-31=done")
	if err := st.SetRunState(ctx, r.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	if _, _, err := continuedRun(ctx, st, cli.RunOptions{Continue: r.ID}); !errors.Is(err, ErrRefused) {
		t.Errorf("continuedRun of a run with every ticket done = %v, want refused", err)
	}
}
