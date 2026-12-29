package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// sentBack records DEV-40 being sent back in run r, one way or another.
type sentBack func(t *testing.T, st *store.Store, r store.Run)

func bouncedBack(t *testing.T, st *store.Store, r store.Run) {
	t.Helper()
	if _, err := st.RequestResume(context.Background(), store.Resume{RunID: r.ID, TicketKey: "DEV-40", By: "Tess",
		Reason: "a tester moved it to QA Failed", Round: 1, PR: 50}); err != nil {
		t.Fatal(err)
	}
}

// heldOnNoChange files afm's item on a rebuild of DEV-40 that changed no
// file, as when something other than a tester had it built again.
func heldOnNoChange(t *testing.T, st *store.Store, r store.Run) {
	t.Helper()
	if _, err := st.FilePersonDecision(context.Background(), store.PersonDecision{RunID: r.ID, Asker: "afm",
		Kind: store.PersonDecisionOperator, Question: "DEV-40's build changed no file, so afm delivered nothing. Build it again?",
		Tickets: []string{"DEV-40"}, Hold: []string{"DEV-40"}, Options: []string{"Build it again", "Keep it held"},
		Recommended: 1, Reason: "nothing changed"}); err != nil {
		t.Fatal(err)
	}
}

// A ticket sent back and held in the same run still has its rejected pull
// request merged on GitHub, found by the ticket's key. That merge is what
// was sent back, so it finishes nothing; one made since does.
func TestSweepIgnoresMergesMadeBeforeATicketWasSentBack(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		sentBack sentBack
		later    bool // the pull request merged after it was sent back
		state    string
		moves    []string
	}{
		{name: "bounced, older merge", sentBack: bouncedBack, state: scheduler.StateHeld},
		{name: "held on no change, older merge", sentBack: heldOnNoChange, state: scheduler.StateHeld},
		{name: "bounced, merged since", sentBack: bouncedBack, later: true, state: scheduler.StateDone,
			moves: []string{"DEV-40 to Done"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newBackendFixture(t)
			held := runWith(t, f.st, store.RunRunning,
				store.Ticket{Key: "DEV-40", State: scheduler.StateHeld, Branch: "afm/dev-40-qa1"})
			time.Sleep(5 * time.Millisecond)
			mergedAt := time.Now()
			time.Sleep(5 * time.Millisecond)
			tt.sentBack(t, f.st, held)
			if tt.later {
				mergedAt = time.Now().Add(time.Minute)
			}
			merges := &fakeMerges{found: map[string][]github.MergedPull{"search DEV-40": {
				{Number: 50, Title: "feat: first go (DEV-40)", Head: "afm/dev-40", MergeCommit: "c50", MergedAt: mergedAt}}}}
			mover := &fakeMover{status: map[string]string{"DEV-40": "In Progress"}}
			f.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
			f.b.cfg.Mover = func() (ticketMover, error) { return mover, nil }

			f.b.sweep(context.Background())

			got, err := f.st.GetTicket(context.Background(), held.ID, "DEV-40")
			if err != nil || got.State != tt.state {
				t.Errorf("DEV-40 = %+v, %v; want %s", got, err, tt.state)
			}
			if !slices.Equal(mover.moves, tt.moves) {
				t.Errorf("tracker moves = %q, want %q", mover.moves, tt.moves)
			}
		})
	}
}

// Neither a ticket waiting on a sent back one as its blocker, nor one held
// until it merges, takes its rejected pull request for its merge.
func TestASentBackTicketsOldMergeUnblocksNothing(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := runWith(t, f.st, store.RunRunning, store.Ticket{Key: "DEV-40", State: scheduler.StateHeld})
	merged := github.MergedPull{Number: 50, Head: "afm/dev-40", MergeCommit: "c50", MergedAt: time.Now()}
	time.Sleep(5 * time.Millisecond)
	bouncedBack(t, f.st, r)
	gh := &fakeMerges{found: map[string][]github.MergedPull{"search DEV-40": {merged}}}
	open := func(string) (mergeFinder, error) { return gh, nil }

	mb := mergedBlockers{st: f.st, tr: describedTickets{"DEV-40": ""}, main: "o/r", bases: map[string]string{"o/r": ""}, open: open}
	if pr, ok, err := mb.MergedBlocker(ctx, "", "DEV-40"); err != nil || ok {
		t.Errorf("MergedBlocker = %+v, %v, %v; want not merged", pr, ok, err)
	}

	f.b.cfg.Merges = open
	m := &merges{b: f.b, finders: map[string]mergeFinder{}}
	how, _, err := m.waitedFor(ctx, "o/r", "DEV-40", merged.MergedAt.Add(-time.Hour))
	if err != nil || how != "" {
		t.Errorf("waitedFor = %q, %v; want not merged", how, err)
	}
}
