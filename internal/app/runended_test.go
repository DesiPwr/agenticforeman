package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// An answer to a decision whose run a person stopped is not applied,
// and the decision, the inbox and the run page all say so, with the
// command that applies it.
func TestAnAnswerToAnEndedRunSaysItIsNotApplied(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := newStarts(f.st)
	f.b.start = s.start
	end := "stopped: run stopped: context canceled"
	r, d := stoppedOnHolds(t, f, end)
	ctx := context.Background()

	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
	if err != nil {
		t.Fatalf("AnswerDecision: %v", err)
	}
	want := fmt.Sprintf("Run %d ended before it applied this answer, so it is not applied. Apply it with: afm run --continue %d", r.ID, r.ID)
	if got.NotApplied != want {
		t.Errorf("answer's NotApplied = %q, want %q", got.NotApplied, want)
	}
	shown, err := f.b.Decision(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if shown.NotApplied != want {
		t.Errorf("decision's NotApplied = %q, want %q", shown.NotApplied, want)
	}

	items, err := f.b.Inbox(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == api.InboxAnswerNotApplied })
	if i < 0 {
		t.Fatalf("inbox = %+v, want an item saying the answer is not applied", items)
	}
	if it := items[i]; it.Decision != d.ID || it.RunID != r.ID || !strings.Contains(it.Text, want) {
		t.Errorf("inbox item = %+v, want decision %d of run %d saying %q", it, d.ID, r.ID, want)
	}

	st, err := f.b.RunStatus(ctx, api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if st.Run.Ended != end {
		t.Errorf("run's Ended = %q, want %q", st.Run.Ended, end)
	}
	if len(st.Run.Decisions) != 1 || st.Run.Decisions[0].ID != d.ID || st.Run.Decisions[0].NotApplied != want {
		t.Errorf("run's Decisions = %+v, want decision %d not applied", st.Run.Decisions, d.ID)
	}
	if !strings.Contains(st.Text, want) {
		t.Errorf("status text = %q, want it to say %q", st.Text, want)
	}
}

// The run page names the decisions still open for an ended run's tickets.
func TestAnEndedRunShowsItsOpenDecisions(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r, d := stoppedOnHolds(t, f, "stopped: run stopped: context canceled")
	st, err := f.b.RunStatus(context.Background(), api.RunRef(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Run.Decisions) != 1 || st.Run.Decisions[0].ID != d.ID || st.Run.Decisions[0].State != store.PersonDecisionOpen {
		t.Errorf("run's Decisions = %+v, want open decision %d", st.Run.Decisions, d.ID)
	}
	if want := fmt.Sprintf("decision %d", d.ID); !strings.Contains(st.Text, want) {
		t.Errorf("status text = %q, want it to name %s", st.Text, want)
	}
}

// A run ended with a ticket held for no decision beside another held for
// a decision: a run that ran out of work is continued by the answer even
// when another ticket it left is held for something else.
func TestAnsweringContinuesARunThatRanOutOfWorkBesideAnotherHold(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	s := newStarts(f.st)
	f.b.start = s.start
	r, d := stoppedOnHolds(t, f, "stopped: 2 of 2 planned tickets not done: every remaining ticket is held (DEV-138, DEV-140)")
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-140", State: scheduler.StateHeld, Branch: "afm/dev-140", PR: 13}); err != nil {
		t.Fatal(err)
	}

	got, err := f.b.AnswerDecision(ctx, d.ID, api.AnswerOptions{Option: "1", By: "Naresh"})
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
	if got.NotApplied != "" {
		t.Errorf("NotApplied = %q, want none: the continued run applies it", got.NotApplied)
	}
}
