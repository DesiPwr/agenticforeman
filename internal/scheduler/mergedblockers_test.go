package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeMergedBlockers are the blockers GitHub has merged, by key.
type fakeMergedBlockers struct {
	mu     sync.Mutex
	merged map[string]BlockerPR
}

func (f *fakeMergedBlockers) MergedBlocker(_ context.Context, _, blocker string) (BlockerPR, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.merged[blocker]
	return pr, ok, nil
}

// noDirectDone is a workflow with no move from To Do straight to done, as
// some Jira workflows have none from To Do to Ready for QA.
type noDirectDone struct {
	*fakeTracker
	refuseAll bool
}

func (n *noDirectDone) MoveTo(ctx context.Context, key, state string) error {
	if n.refuseAll && key == "XY-9" {
		return errors.New("no transition")
	}
	if n.stateOf(key) == "To Do" && state == "Done" {
		return errors.New("no transition from To Do to Done")
	}
	return n.fakeTracker.MoveTo(ctx, key, state)
}

func TestTicketWaitingOnABlockerMergedOnGitHubStarts(t *testing.T) {
	t.Parallel()
	pr := BlockerPR{Key: "XY-9", Repo: "o/r", PR: 679, State: "MERGED", MergeCommit: "abc123", URL: "https://github.com/o/r/pull/679"}
	cases := []struct {
		name      string
		status    string
		refuseAll bool
		want      string // the blocker's status after
	}{
		{name: "blocker in To Do goes through In Progress", status: "To Do", want: "Done"},
		{name: "blocker in In Progress", status: "In Progress", want: "Done"},
		{name: "a move the tracker refuses", status: "To Do", refuseAll: true, want: "To Do"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.tracker.state["XY-9"] = c.status
			r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-4"), By: []string{"XY-9"}}}
			tr := &noDirectDone{fakeTracker: r.tracker, refuseAll: c.refuseAll}
			s := r.scheduler(t, 1)
			s.d.Tracker = tr
			s.cfg.DoneState = "Done"
			mb := &fakeMergedBlockers{merged: map[string]BlockerPR{"XY-9": pr}}
			s.d.MergedBlockers = mb
			if err := finish(t, runAsync(context.Background(), s)); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tk := r.ticket(t, "DEV-4"); tk.State != StateDone {
				t.Errorf("DEV-4 = %q waiting %q, want built and done", tk.State, tk.Waits)
			}
			if got := r.tracker.stateOf("XY-9"); got != c.want {
				t.Errorf("XY-9 is %q in the tracker, want %q", got, c.want)
			}
			checkMergedComment(t, r.tracker.comments["XY-9"], pr, c.want == "Done")
			checkBlockerMergedEvent(t, r, "DEV-4", "XY-9")
		})
	}
}

// checkMergedComment checks the blocker has one Merged: comment naming pr
// and its commit when moved, and none when not.
func checkMergedComment(t *testing.T, comments []string, pr BlockerPR, moved bool) {
	t.Helper()
	hasMerged := slices.ContainsFunc(comments, func(s string) bool {
		return strings.HasPrefix(s, "Merged: ") && strings.Contains(s, pr.URL) && strings.Contains(s, pr.MergeCommit)
	})
	if hasMerged != moved || (moved && len(comments) != 1) {
		t.Errorf("%s's comments = %q, want one Merged: comment naming the pull request and commit: %v", pr.Key, comments, moved)
	}
}

// checkBlockerMergedEvent checks key's timeline says blocker was found
// merged on GitHub, once.
func checkBlockerMergedEvent(t *testing.T, r *rig, key, blocker string) {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, key, EventBlockerMerged)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Body, blocker) || !strings.Contains(evs[0].Body, "merged on GitHub") {
		t.Errorf("%s's blocker merged events = %+v, want one saying %s was found merged on GitHub", key, evs, blocker)
	}
}

func TestTicketWaitingOnABlockerNotMergedStillWaits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tracker.blocked = []tracker.Blocked{{Ticket: readyTicket("DEV-4"), By: []string{"XY-9", "XY-10"}}}
	s := r.scheduler(t, 1)
	s.cfg.DoneState = "Done"
	// One of its two blockers merged: it still waits for the other.
	s.d.MergedBlockers = &fakeMergedBlockers{merged: map[string]BlockerPR{"XY-9": {Key: "XY-9", PR: 1, State: "MERGED", MergeCommit: "c1"}}}
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.tracker.stateOf("XY-9"); got != "Done" {
		t.Errorf("XY-9 is %q, want moved to Done", got)
	}
	evs, err := r.store.ListEvents(context.Background(), r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Subject == "DEV-4" && e.Kind == EventTicketState && e.Body == StateBuilding {
			t.Fatalf("DEV-4 started while XY-10 is not merged")
		}
	}
	if _, err := r.store.GetTicket(context.Background(), r.runID, "DEV-4"); err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}
