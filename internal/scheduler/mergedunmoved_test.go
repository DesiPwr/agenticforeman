package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// afterMerge is where a merge moves a ticket in these tests, as the pack
// had it: the tracker's Done is past it.
const afterMerge = "Ready for QA"

// stuckTracker is Linear holding a ticket at one status once its pull
// request merges: a move to any other reads back as that status, as Linear
// did when it closed T-1 on its merge. It records every move.
type stuckTracker struct {
	*fakeTracker
	mu    sync.Mutex
	stuck map[string]string
	moves []string // "KEY>State", failed ones too
}

func (s *stuckTracker) MoveTo(ctx context.Context, key, state string) error {
	s.mu.Lock()
	s.moves = append(s.moves, key+">"+state)
	to, ok := s.stuck[key]
	s.mu.Unlock()
	if !ok || to == state {
		return s.fakeTracker.MoveTo(ctx, key, state)
	}
	s.fakeTracker.mu.Lock()
	s.state[key] = to
	s.fakeTracker.mu.Unlock()
	return fmt.Errorf("move %s to %s: reads back as %q: %w", key, state, to, tracker.ErrReadBack)
}

// stick has the tracker hold key at status from now on.
func (s *stuckTracker) stick(key, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stuck[key] = status
	s.fakeTracker.mu.Lock()
	s.state[key] = status
	s.fakeTracker.mu.Unlock()
}

// movesSince are the moves made after the first n.
func (s *stuckTracker) movesSince(n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.moves[n:])
}

func (s *stuckTracker) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.moves)
}

// unmovedRun builds DEV-1 on a real repo with fake GitHub, its tracker
// a stuckTracker and a merge moving it to afterMerge, and waits until its
// pull request is ready.
func unmovedRun(ctx context.Context, t *testing.T) (*rig, *realRepo, *stuckTracker, chan error) {
	t.Helper()
	repo := newRealRepo(t, "o/api")
	r := newRig(t, "DEV-1")
	run, err := r.store.CreateRun(ctx, store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/api"})
	if err != nil {
		t.Fatal(err)
	}
	r.runID = run.ID
	tr := &stuckTracker{fakeTracker: r.tracker, stuck: map[string]string{}}
	r.builder.onStart = func(key string) {
		if err := commitIn(worktreeOf(repo, key), "app.txt", "v1\n", "feat(app): first cut (DEV-1)"); err != nil {
			t.Errorf("build %s: %v", key, err)
		}
	}
	pub, err := ship.New(tr, repo.gh, github.Push, ship.Config{Base: "main", Remote: "origin", ReviewState: "In Review", DoneState: afterMerge})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Deps{
		Tracker: tr, Sandboxes: repo.sbx, Bases: repo.sbx, Builder: r.builder, Gate: r.gate,
		Shipper: pub, CI: repo.gh, Store: r.store, Surfaces: r.store, Questions: r.store,
	}, Config{
		RunID: r.runID, Query: tracker.Query{Team: "DEV", Project: "E", State: "Todo"},
		Pools:        Pools{Builder: Pool{Min: 1, Max: 1}, QA: Pool{Min: 1, Max: 2}, Reviewer: Pool{Min: 1, Max: 1}, MaxAgents: 4},
		PollInterval: 20 * time.Millisecond, InProgressState: "In Progress", Base: "origin/main", DoneState: afterMerge,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := runAsync(ctx, s)
	waitLong(t, "the pull request ready, its CI passed", func() bool { return r.hasEvent(t, "DEV-1", EventCIPassed) })
	return r, repo, tr, done
}

// pushToMain moves the remote's base on, as another ticket's merge would.
func pushToMain(t *testing.T, repo *realRepo) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(work), "clone", "-q", repo.remote, work)
	writeFile(t, filepath.Join(work, "app.txt"), "someone else's\n")
	git(t, work, "add", ".")
	git(t, work, "commit", "-q", "-m", "feat(app): another ticket")
	git(t, work, "push", "-q", "origin", "HEAD:main")
}

// A person merged T-1's pull request and the tracker closed it as Done on
// the merge. Otherwise every poll tries to move it to Ready for QA, which
// reads back as Done, and the run never has it done. The merge ends the
// ticket and nothing is written.
func TestAMergedTicketTheTrackerHasDoneIsDoneWithNoTrackerWrite(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	r, repo, tr, done := unmovedRun(ctx, t)

	tr.stick("DEV-1", "Done")
	before := tr.count()
	repo.gh.merge(t, "DEV-1")

	waitLong(t, "the ticket done", func() bool { return r.ticket(t, "DEV-1").State == StateDone })
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if moves := tr.movesSince(before); len(moves) != 0 {
		t.Errorf("tracker moves after the merge = %v, want none: the tracker had it Done", moves)
	}
	if st := tr.stateOf("DEV-1"); st != "Done" {
		t.Errorf("DEV-1 in the tracker = %s, want Done", st)
	}
	if c := r.tracker.commentsOn("DEV-1"); slices.ContainsFunc(c, func(b string) bool { return strings.HasPrefix(b, "Merged:") }) {
		t.Errorf("afm commented %v on a ticket the tracker had Done, want no write", c)
	}
}

// The same merge with a tracker whose move keeps failing on read-back, and
// a base that moves five hours on, as on 15 Dec: afm read the merged branch
// as a stale pull request, stalled it, built it again and moved it back to
// In Progress. Now it is done on the merge: it is never built, stalled or
// moved again, the move is tried a few times further apart, and the person
// is told once, after the second failure.
func TestAMergedTicketWhoseMoveKeepsFailingIsDoneAndNeverBuiltAgain(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	r, repo, tr, done := unmovedRun(ctx, t)

	tr.stick("DEV-1", "In Review")
	before := tr.count()
	repo.gh.merge(t, "DEV-1")
	waitLong(t, "the ticket done", func() bool { return r.ticket(t, "DEV-1").State == StateDone })
	pushToMain(t, repo)

	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(r.builder.starts); n != 1 {
		t.Errorf("builders started = %d, want 1: a merged ticket was built again", n)
	}
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Errorf("DEV-1 = %s, want done", tk.State)
	}
	moves := tr.movesSince(before)
	for _, m := range moves {
		if m != "DEV-1>"+afterMerge {
			t.Errorf("moved %s after the merge, want only moves to %s", m, afterMerge)
		}
	}
	// The run polls every 20ms and runs for well over twenty polls; tried on
	// each it would move far more often than its tries allow.
	if len(moves) < 2 || len(moves) > maxMoveTries {
		t.Errorf("moves after the merge = %d (%v), want 2 to %d, backed off", len(moves), moves, maxMoveTries)
	}
	var told []store.Message
	for _, m := range r.messagesTo(t, hub.Operator) {
		if strings.Contains(m.Body, "DEV-1") && strings.Contains(m.Body, afterMerge) {
			told = append(told, m)
		}
	}
	if len(told) != 1 {
		t.Errorf("person told %d times of the failing move, want once: %+v", len(told), told)
	}
	if r.hasEvent(t, "DEV-1", EventStalled) {
		t.Error("the merged ticket was stalled")
	}
}
