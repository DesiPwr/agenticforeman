package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A worker's ticket that changed no file is held on the operator's decision
// too, with nothing said on the ticket.
func TestAWorkerTicketWithNoFileChanged(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w.buildErr = fmt.Errorf("worker: %w", &ship.NoChange{Branch: "afm/dev-2", Summary: "nothing to do", Commits: []string{"chore: ran it"}})
	s := r.scheduler(t, 1)
	s.d.Decisions = r.store
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)
	key := workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	d := waitForNoChangeHold(t, r, key)
	for _, want := range []string{"nothing to do", "chore: ran it"} {
		if !strings.Contains(d.Question, want) {
			t.Errorf("question = %q, want it to hold %q", d.Question, want)
		}
	}
	checkNotDelivered(t, r, key)
	cancel()
	<-done
}

// waitForNoChangeHold waits for key to be held on the one decision afm
// files about its empty build, and returns it.
func waitForNoChangeHold(t *testing.T, r *rig, key string) store.PersonDecision {
	t.Helper()
	var all []store.PersonDecision
	waitFor(t, key+" held on its empty build", func() bool {
		var err error
		if all, err = r.store.TicketPersonDecisions(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		return len(all) > 0 && r.ticket(t, key).State == StateHeld
	})
	if len(all) != 1 {
		t.Fatalf("decisions = %+v, want one", all)
	}
	d := all[0]
	if d.Asker != decision.AskerAfm || d.Kind != store.PersonDecisionOperator || !slices.Equal(d.Hold, []string{key}) {
		t.Errorf("decision = %+v, want afm's operator item holding %s", d, key)
	}
	return d
}

// checkNotDelivered checks key has no pull request, nothing said on it, and
// was moved neither to review nor to done.
func checkNotDelivered(t *testing.T, r *rig, key string) {
	t.Helper()
	wantNoNotes(t, r, key)
	if st := r.tracker.stateOf(key); st == "In Review" || st == "Done" {
		t.Errorf("tracker state = %s, want the ticket not delivered", st)
	}
	if tk := r.ticket(t, key); tk.PR != 0 {
		t.Errorf("%s has pull request %d, want none", key, tk.PR)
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
// ticket stalls, and its worktree keeps the work.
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
	checkNotDelivered(t, n.r, "DEV-1")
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
	waitForNoChangeHold(t, n.r, "DEV-1")
	cancel()
	<-n.done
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
	s.d.Decisions = r.store
	pub, err := ship.New(r.tracker, repo.gh, github.Push, ship.Config{Base: "main", Remote: "origin",
		ReviewState: "In Review", DoneState: "Done", Unchanged: ship.GitUnchanged("origin/main")})
	if err != nil {
		t.Fatal(err)
	}
	s.d.Shipper = pub
	return &noChangeRun{r: r, repo: repo, s: s}
}

const opsRecord = "chore(ops): ran the repair (DEV-1)\n\nrepaired 3 rows on staging"

func TestABranchWithNoFileChangedIsHeldOnOneDecisionNotDelivered(t *testing.T) {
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
			n := startNoChangeRun(ctx, t, tt.build)
			d := waitForNoChangeHold(t, n.r, "DEV-1")
			for _, want := range []string{"repaired 3 rows on staging", "did it"} {
				if !strings.Contains(d.Question, want) {
					t.Errorf("question = %q, want the builder's report: %q", d.Question, want)
				}
			}
			checkNotDelivered(t, n.r, "DEV-1")
			if got := n.repo.gh.count(); got != 0 {
				t.Errorf("pull requests opened = %d, want none", got)
			}
			cancel()
			<-n.done
		})
	}
}

// Answering the empty build's decision either builds the ticket again with
// the note, or keeps it held.
func TestAnEmptyBuildsDecisionAnswered(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, choice, state string
	}{
		{name: "build again", choice: "1", state: StateReview},
		{name: "keep held", choice: "2", state: StateHeld},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 3*waitLimit)
			defer cancel()
			n := prepareNoChangeRun(t, func(dir string) error {
				return builderGit(dir, "commit", "-q", "--allow-empty", "-m", opsRecord)
			})
			n.r.builder.onResume = func(key string) {
				if err := commitIn(worktreeOf(n.repo, key), "app.txt", "v1\n", "fix(app): do it (DEV-1)"); err != nil {
					t.Errorf("build %s again: %v", key, err)
				}
			}
			n.run(ctx)
			d := waitForNoChangeHold(t, n.r, "DEV-1")
			if _, err := decision.Answer(ctx, n.r.store, d.ID, tt.choice, "look at app.txt", "Naresh", decision.ViaAfm); err != nil {
				t.Fatal(err)
			}
			waitForApplied(t, n.r, d.ID)
			waitForState(t, n.r, "DEV-1", tt.state)
			wantNoNotes(t, n.r, "DEV-1")
			if tt.state == StateReview {
				checkResumedWith(t, n.r, "look at app.txt")
			}
			cancel()
			<-n.done
		})
	}
}

// waitForApplied waits for decision id's answer to be carried out.
func waitForApplied(t *testing.T, r *rig, id int64) {
	t.Helper()
	waitFor(t, "the decision applied", func() bool {
		got, err := r.store.PersonDecisionByID(context.Background(), id)
		return err == nil && !got.AppliedAt.IsZero()
	})
}

// checkResumedWith checks one builder was resumed, told note.
func checkResumedWith(t *testing.T, r *rig, note string) {
	t.Helper()
	r.builder.mu.Lock()
	resumes := slices.Clone(r.builder.resumes)
	r.builder.mu.Unlock()
	if len(resumes) != 1 || !strings.Contains(resumes[0].Brief+resumes[0].Prompt, note) {
		t.Errorf("resumes = %+v, want one with the note %q", resumes, note)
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
	if err := finish(t, n.done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if st := n.r.tracker.stateOf("DEV-1"); st != "Done" {
		t.Errorf("tracker state = %s, want Done", st)
	}
	wantNoNotes(t, n.r, "DEV-1")
}
