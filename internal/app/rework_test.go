package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestReworkOfAnOpenPullRequestIsKeptForItsRun(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	got, err := f.b.Rework(ctx, api.Latest, "DEV-28", api.ReworkOptions{Note: "rename the --run flag", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	want := api.ReworkResult{Ticket: "DEV-28", RunID: f.run.ID, PR: 8, By: "ana", Note: "rename the --run flag", Round: 1, Rounds: 2}
	if got != want {
		t.Errorf("Rework = %+v, want %+v", got, want)
	}
	pending, err := f.st.PendingReworks(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].TicketKey != "DEV-28" || pending[0].PR != 8 || pending[0].Note != "rename the --run flag" || pending[0].By != "ana" {
		t.Errorf("pending reworks = %+v, want the one asked", pending)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-28", EventReworkAsked)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "rename the --run flag") {
		t.Errorf("rework events = %v, %v; want one with the note", evs, err)
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	last := steps[len(steps)-1]
	if last.Title != "Sent back by ana" || !strings.Contains(last.Detail, "rename the --run flag") || last.Actor.Name != "ana" {
		t.Errorf("last timeline step = %+v, want the rework with its note", last)
	}
}

func TestReworkCountsTheRoundsAlreadyMade(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventChangesRound, Subject: "DEV-28", Body: `{"pr":8,"round":1}`}); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.Rework(ctx, api.Latest, "DEV-28", api.ReworkOptions{Note: "one more", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Round != 2 || got.Rounds != 2 {
		t.Errorf("Rework round %d of %d, want round 2 of 2", got.Round, got.Rounds)
	}
}

func TestReworkIsRefusedWithoutAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name, key, want string
		run             func(f *backendFixture) api.RunRef
		is              error
	}{
		{"merged", "DEV-30", "pull request 9 is merged", nil, api.ErrConflict},
		{"closed", "DEV-32", "pull request 11 is closed", nil, api.ErrConflict},
		{"building", "DEV-29", "has no open pull request", nil, api.ErrConflict},
		{"unknown", "DEV-99", "DEV-99", nil, api.ErrNotFound},
		{"run not running", "DEV-40", "run 1 is finished", func(*backendFixture) api.RunRef { return 1 }, api.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := refusalFixture(t)
			ref := api.Latest
			if tc.run != nil {
				ref = tc.run(f)
			}
			_, err := f.b.Rework(ctx, ref, tc.key, api.ReworkOptions{Note: "too late", By: "ana"})
			if !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Rework = %v, want %v saying %q", err, tc.is, tc.want)
			}
			nothingSent(t, f)
		})
	}
}

// refusalFixture adds a ticket whose pull request closed, and one in review
// in the finished run 1.
func refusalFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := newBackendFixture(t)
	for _, tk := range []store.Ticket{
		{RunID: f.run.ID, Key: "DEV-32", State: scheduler.StateClosed, Branch: "afm/dev-32", PR: 11},
		{RunID: 1, Key: "DEV-40", State: scheduler.StateReview, Branch: "afm/dev-40", PR: 3},
	} {
		if err := f.st.SaveTicket(context.Background(), tk); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func nothingSent(t *testing.T, f *backendFixture) {
	t.Helper()
	for _, run := range []int64{1, f.run.ID} {
		if pending, _ := f.st.PendingReworks(context.Background(), run); len(pending) != 0 {
			t.Errorf("pending reworks of run %d = %+v, want nothing sent", run, pending)
		}
	}
}

// A held or stalled ticket whose pull request is open is sent back as one in
// review is, so a person can still rework it after a restart.
func TestReworkOfAHeldTicketWithAnOpenPullRequestIsKept(t *testing.T) {
	t.Parallel()
	for _, state := range []string{scheduler.StateHeld, scheduler.StateStalled} {
		t.Run(state, func(t *testing.T) {
			f := newBackendFixture(t)
			ctx := context.Background()
			if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "XY-4062", State: state, Branch: "afm/xy-4062", PR: 1791}); err != nil {
				t.Fatal(err)
			}
			got, err := f.b.Rework(ctx, api.Latest, "XY-4062", api.ReworkOptions{Note: "fix the flaky test", By: "ana"})
			if err != nil {
				t.Fatalf("Rework: %v", err)
			}
			if got.RunID != f.run.ID || got.PR != 1791 {
				t.Errorf("Rework = %+v, want run %d's pull request 1791", got, f.run.ID)
			}
			pending, err := f.st.PendingReworks(ctx, f.run.ID)
			if err != nil || len(pending) != 1 || pending[0].PR != 1791 {
				t.Errorf("pending reworks = %+v, %v; want the note kept for pull request 1791", pending, err)
			}
		})
	}
}

func TestReworkOfAHeldTicketWithoutAPullRequestIsRefused(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "XY-4061", State: scheduler.StateHeld, Branch: "afm/xy-4061"}); err != nil {
		t.Fatal(err)
	}
	_, err := f.b.Rework(ctx, api.Latest, "XY-4061", api.ReworkOptions{Note: "fix it", By: "ana"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "no open pull request") {
		t.Errorf("Rework = %v, want a conflict saying it has no open pull request", err)
	}
	nothingSent(t, f)
}

func TestReworkNeedsANote(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	_, err := f.b.Rework(context.Background(), api.Latest, "DEV-28", api.ReworkOptions{Note: " ", By: "ana"})
	if !errors.Is(err, api.ErrInvalid) {
		t.Errorf("Rework with no note = %v, want ErrInvalid", err)
	}
}

// A held ticket whose row lost its pull request, as an earlier hold that
// named none left it, is sent back with the pull request its run's events
// name, and its row has it again for the run to find.
func TestReworkOfAHeldTicketFindsThePullRequestItsRowLost(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "XY-4062", State: scheduler.StateHeld, Waits: scheduler.WaitTracker}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStallHeld, Subject: "XY-4062",
		Body: `{"reason":"CI kept failing","pr":1791,"attempt":1}`}); err != nil {
		t.Fatal(err)
	}
	got, err := f.b.Rework(ctx, api.Latest, "XY-4062", api.ReworkOptions{Note: "fix the flaky test", By: "ana"})
	if err != nil {
		t.Fatalf("Rework: %v", err)
	}
	if got.PR != 1791 {
		t.Errorf("Rework = %+v, want pull request 1791", got)
	}
	if tk, _ := f.st.GetTicket(ctx, f.run.ID, "XY-4062"); tk.State != scheduler.StateHeld || tk.PR != 1791 {
		t.Errorf("XY-4062 = %+v, want held with pull request 1791 again", tk)
	}
	pending, err := f.st.PendingReworks(ctx, f.run.ID)
	if err != nil || len(pending) != 1 || pending[0].PR != 1791 {
		t.Errorf("pending reworks = %+v, %v; want the note kept for pull request 1791", pending, err)
	}
}

func TestReworkDoesNotRecoverAPullRequestGitHubMerged(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	f.prs.pulls[1791] = github.Pull{Number: 1791, State: github.Merged}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "XY-4062", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStallHeld, Subject: "XY-4062", Body: `{"pr":1791}`}); err != nil {
		t.Fatal(err)
	}
	_, err := f.b.Rework(ctx, api.Latest, "XY-4062", api.ReworkOptions{Note: "fix it", By: "ana"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "no open pull request") {
		t.Errorf("Rework = %v, want a conflict saying it has no open pull request", err)
	}
	nothingSent(t, f)
}
