package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// noChangeShipper records and finishes tickets as the fake shipper does,
// keeping what it was told.
type noChangeShipper struct {
	*fakeShipper
	recordErr error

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
	return nil
}

// check checks what was first recorded and every ticket finished.
func (s *noChangeShipper) check(t *testing.T, recorded string, finished []ship.Unmoved) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recorded) == 0 || s.recorded[0] != recorded {
		t.Errorf("recorded = %v, want %q", s.recorded, recorded)
	}
	if fmt.Sprint(s.finished) != fmt.Sprint(finished) {
		t.Errorf("finished = %+v, want %+v", s.finished, finished)
	}
}

// A worker's ticket that changed no file is recorded and finished too; one
// whose record cannot be posted stalls rather than lose it.
func TestAWorkerTicketWithNoFileChanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		recordErr error
		state     string
		finishes  bool
	}{
		{name: "recorded", state: StateDone, finishes: true},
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
			var finished []ship.Unmoved
			if tt.finishes {
				// Whichever ticket the worker was given.
				finished = []ship.Unmoved{{Merged: ship.Merged{Key: key}, NoChange: true}}
			}
			sh.check(t, key+": chore: ran it", finished)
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

// noChangeRun is DEV-1 built by build in a real repo, shipped by a real
// publisher that reads whether any file changed.
type noChangeRun struct {
	r    *rig
	repo *realRepo
	s    *Scheduler
	done chan error
}

func startNoChangeRun(ctx context.Context, t *testing.T, build func(dir string) error) *noChangeRun {
	t.Helper()
	n := prepareNoChangeRun(t, build)
	n.run(ctx)
	return n
}

func (n *noChangeRun) run(ctx context.Context) { n.done = runAsync(ctx, n.s) }

// A builder that leaves its work uncommitted has not changed nothing: the
// ticket is not finished, and its worktree keeps the work.
func TestUncommittedWorkIsNotFinishedAsNoChange(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	n := startNoChangeRun(ctx, t, func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "fix.txt"), []byte("fixed\n"), 0o600)
	})
	if err := finish(t, n.done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := n.r.ticket(t, "DEV-1"); tk.State == StateDone {
		t.Errorf("DEV-1 = %s, want it left for a person", tk.State)
	}
	if st := n.r.tracker.stateOf("DEV-1"); st == "Done" {
		t.Error("the tracker has DEV-1 Done with its work uncommitted")
	}
	if c := strings.Join(n.r.tracker.commentsOn("DEV-1"), "\n"); strings.Contains(c, "No code changed") {
		t.Errorf("comments = %q, want none saying no code changed", c)
	}
	if _, err := os.Stat(filepath.Join(worktreeOf(n.repo, "DEV-1"), "fix.txt")); err != nil {
		t.Errorf("the uncommitted file is gone: %v", err)
	}
}

// What afm's own checks left in the worktree is not the builder's work.
func TestCheckOutputDoesNotKeepATicketFromBeingUnchanged(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	var n *noChangeRun
	n = prepareNoChangeRun(t, func(dir string) error {
		if err := builderGit(dir, "commit", "-q", "--allow-empty", "-m", opsRecord); err != nil {
			return err
		}
		var werr error
		wrote, err := checkoutput.Run(ctx, dir, "make test", func() {
			werr = os.WriteFile(filepath.Join(dir, "coverage.out"), []byte("ok\n"), 0o600)
		})
		if err := errors.Join(err, werr); err != nil {
			return err
		}
		body, err := json.Marshal(wrote)
		if err != nil {
			return fmt.Errorf("encode the check's record: %w", err)
		}
		_, err = n.r.store.AppendEvent(ctx, store.Event{RunID: n.r.runID, Kind: checkoutput.EventWrote, Subject: "DEV-1", Body: string(body)})
		return err
	})
	n.run(ctx)
	n.ended(t, 0)
}

// prepareNoChangeRun is startNoChangeRun before the run starts.
func prepareNoChangeRun(t *testing.T, build func(dir string) error) *noChangeRun {
	t.Helper()
	repo := newRealRepo(t, "o/api")
	r := newRig(t, "DEV-1")
	r.builder.onStart = func(key string) {
		if err := build(worktreeOf(repo, key)); err != nil {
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
	return &noChangeRun{r: r, repo: repo, s: s}
}

// ended waits for the run to end with DEV-1 done, with pull request pr, and
// returns its comments.
func (n *noChangeRun) ended(t *testing.T, pr int) string {
	t.Helper()
	if err := finish(t, n.done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := n.repo.gh.count(); got != pr {
		t.Fatalf("pull requests opened = %d, want %d", got, pr)
	}
	if tk := n.r.ticket(t, "DEV-1"); tk.State != StateDone || tk.PR != pr {
		t.Errorf("DEV-1 = %s with pull request %d, want done with %d", tk.State, tk.PR, pr)
	}
	if st := n.r.tracker.stateOf("DEV-1"); st != "Done" {
		t.Errorf("tracker state = %s, want Done", st)
	}
	return strings.Join(n.r.tracker.commentsOn("DEV-1"), "\n---\n")
}

const opsRecord = "chore(ops): ran the repair (DEV-1)\n\nrepaired 3 rows on staging"

func TestABranchWithNoFileChangedOpensNoPullRequestAndFinishesTheTicket(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		build func(dir string) error
	}{
		{name: "empty commits", build: func(dir string) error {
			return builderGit(dir, "commit", "-q", "--allow-empty", "-m", opsRecord)
		}},
		{name: "a change that was reverted", build: func(dir string) error {
			if err := commitIn(dir, "app.txt", "v1\n", opsRecord); err != nil {
				return err
			}
			return builderGit(dir, "revert", "--no-edit", "HEAD")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
			defer cancel()
			comments := startNoChangeRun(ctx, t, tt.build).ended(t, 0)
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

func TestABranchWithAFileChangedPublishesAsBefore(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
	defer cancel()
	n := startNoChangeRun(ctx, t, func(dir string) error {
		return commitIn(dir, "app.txt", "v1\n", "feat(app): first cut (DEV-1)")
	})
	waitForState(t, n.r, "DEV-1", StateReview)
	if st := n.r.tracker.stateOf("DEV-1"); st != "In Review" {
		t.Errorf("tracker state = %s, want In Review", st)
	}
	n.repo.gh.merge(t, "DEV-1")
	if comments := n.ended(t, 1); strings.Contains(comments, "No code changed") {
		t.Errorf("comments = %q, want none saying no code changed", comments)
	}
}
