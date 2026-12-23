package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
)

// noChangeShipper records and finishes tickets as the fake shipper does,
// keeping what it was told.
type noChangeShipper struct {
	*fakeShipper
	recordErr, moveErr error

	mu       sync.Mutex
	recorded []string
	finished []ship.Unmoved
}

func (s *noChangeShipper) RecordNoChange(_ context.Context, key string, n *ship.NoChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recorded = append(s.recorded, key+": "+strings.Join(n.Commits, ","))
	return s.recordErr
}

func (s *noChangeShipper) FinishMerge(_ context.Context, u ship.Unmoved) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = append(s.finished, u)
	return s.moveErr
}

// A worker's ticket that changed no file is recorded and finished too; one
// whose record cannot be posted stalls rather than lose it.
func TestAWorkerTicketWithNoFileChanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		recordErr error
		state     string
		finished  int
	}{
		{name: "recorded", state: StateDone, finished: 1},
		{name: "record fails", recordErr: errors.New("tracker down"), state: StateStalled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
			w.buildErr = fmt.Errorf("worker: %w", &ship.NoChange{Branch: "afm/dev-2", Commits: []string{"chore: ran it"}})
			s := r.scheduler(t, 1)
			sh := &noChangeShipper{fakeShipper: r.shipper, recordErr: tt.recordErr}
			s.d.Shipper = sh
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := runAsync(ctx, s)
			key := workerStarted(t, w)
			close(w.release)
			close(r.builder.release)
			waitForState(t, r, key, tt.state)
			if tt.state == StateDone {
				if err := finish(t, done); err != nil {
					t.Fatalf("Run: %v", err)
				}
			}
			sh.mu.Lock()
			defer sh.mu.Unlock()
			if want := key + ": chore: ran it"; len(sh.recorded) == 0 || sh.recorded[0] != want {
				t.Errorf("recorded = %v, want %q", sh.recorded, want)
			}
			if tt.state != StateDone {
				return
			}
			if len(sh.finished) != tt.finished || !sh.finished[0].NoChange || sh.finished[0].Key != key {
				t.Errorf("finished = %+v", sh.finished)
			}
			if tk := r.ticket(t, key); tk.PR != 0 {
				t.Errorf("%s has pull request %d, want none", key, tk.PR)
			}
		})
	}
}

// waitForState waits for the run's ticket to read state.
func waitForState(t *testing.T, r *rig, key, state string) {
	t.Helper()
	waitFor(t, key+" "+state, func() bool {
		tk, err := r.store.GetTicket(context.Background(), r.runID, key)
		return err == nil && tk.State == state
	})
}

// builderGit runs git in dir as the builder would.
func builderGit(dir string, args ...string) error {
	if out, err := gitCmd(context.Background(), dir, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, out)
	}
	return nil
}

func TestABranchWithNoFileChangedOpensNoPullRequestAndFinishesTheTicket(t *testing.T) {
	t.Parallel()
	const record = "chore(ops): ran the repair (DEV-1)\n\nrepaired 3 rows on staging"
	tests := []struct {
		name  string
		build func(dir string) error
		prs   int
	}{
		{name: "empty commits", build: func(dir string) error {
			return builderGit(dir, "commit", "-q", "--allow-empty", "-m", record)
		}},
		{name: "a change that was reverted", build: func(dir string) error {
			if err := commitIn(dir, "app.txt", "v1\n", record); err != nil {
				return err
			}
			return builderGit(dir, "revert", "--no-edit", "HEAD")
		}},
		{name: "one file changed", prs: 1, build: func(dir string) error {
			return commitIn(dir, "app.txt", "v1\n", "feat(app): first cut (DEV-1)")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
			defer cancel()
			repo := newRealRepo(t, "o/api")
			r := newRig(t, "DEV-1")
			r.builder.onStart = func(key string) {
				if err := tt.build(worktreeOf(repo, key)); err != nil {
					t.Errorf("build %s: %v", key, err)
				}
			}
			s := oneRepoScheduler(t, r, repo)
			pub, err := ship.New(r.tracker, repo.gh, github.Push, ship.Config{Base: "main", Remote: "origin",
				ReviewState: "In Review", DoneState: "Done", Unchanged: ship.GitUnchanged("origin/main")})
			if err != nil {
				t.Fatal(err)
			}
			s.d.Shipper = pub
			done := runAsync(ctx, s)
			if tt.prs > 0 {
				waitLong(t, "the pull request", func() bool {
					tk, err := r.store.GetTicket(ctx, r.runID, "DEV-1")
					return err == nil && tk.State == StateReview
				})
				if st := r.tracker.stateOf("DEV-1"); st != "In Review" {
					t.Errorf("tracker state = %s, want In Review", st)
				}
				repo.gh.merge(t, "DEV-1")
			}
			if err := finish(t, done); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if n := repo.gh.count(); n != tt.prs {
				t.Fatalf("pull requests opened = %d, want %d", n, tt.prs)
			}
			if tk := r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != tt.prs {
				t.Errorf("DEV-1 = %s with pull request %d, want done with %d", tk.State, tk.PR, tt.prs)
			}
			if st := r.tracker.stateOf("DEV-1"); st != "Done" {
				t.Errorf("tracker state = %s, want Done", st)
			}
			comments := strings.Join(r.tracker.commentsOn("DEV-1"), "\n---\n")
			if tt.prs > 0 {
				if strings.Contains(comments, "No code changed") {
					t.Errorf("comments = %q, want none saying no code changed", comments)
				}
				return
			}
			for _, want := range []string{"No code changed", "repaired 3 rows on staging", "did it"} {
				if !strings.Contains(comments, want) {
					t.Errorf("comments = %q, want them to hold %q", comments, want)
				}
			}
			if strings.Contains(comments, "Pull request opened") || strings.Contains(comments, "Merged:") {
				t.Errorf("comments = %q, want no pull request named", comments)
			}
		})
	}
}
