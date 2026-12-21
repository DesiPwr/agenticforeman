package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// fakeBases is the remote base branch: tests move its head and say which
// tickets' branches conflict with it.
type fakeBases struct {
	mu         sync.Mutex
	head       string
	conflicts  map[string][]string      // what Conflicts reports, by ticket
	left       map[string][]string      // what MergeBase leaves in conflict
	unresolved map[string][]string      // what is still in conflict after the builder's turn
	checkErr   map[string]error         // what Conflicts fails with
	mergeErr   map[string]error         // what MergeBase fails with
	resolveErr map[string]error         // what Unresolved fails with
	checks     []string                 // "DEV-1@b1", one per Conflicts call
	merges     []string                 // tickets MergeBase ran for
	tips       []string                 // the tip each Unresolved call was given
	fetches    int                      // BaseHead calls
	onMerge    func(key string)         // runs as each MergeBase begins
	mergedAt   map[string]string        // the base head each ticket's branch last merged
	againLeft  map[string][]string      // what MergeBaseAgain leaves in conflict
	againFiles map[string][]string      // what a clean MergeBaseAgain changes
	again      []string                 // "DEV-1@b3", one per MergeBaseAgain call
	catchUp    map[string]sandbox.Merge // what CatchUp merges in; none says the branch has the base
	catchUps   []string                 // tickets CatchUp ran for
	dries      []string                 // tickets DryCatchUp ran for
	onCatchUp  func(key string)         // runs as each CatchUp begins
	pull       map[string]sandbox.Merge // what PullBranch merges in; none says the remote has nothing new
}

func newBases(head string) *fakeBases {
	return &fakeBases{
		head: head, conflicts: map[string][]string{}, left: map[string][]string{}, unresolved: map[string][]string{},
		checkErr: map[string]error{}, mergeErr: map[string]error{}, resolveErr: map[string]error{},
		mergedAt: map[string]string{}, againLeft: map[string][]string{}, againFiles: map[string][]string{},
		catchUp: map[string]sandbox.Merge{}, pull: map[string]sandbox.Merge{},
	}
}

// PullBranch merges in what pull says the remote branch brings, once.
func (f *fakeBases) PullBranch(_ context.Context, sb sandbox.Sandbox) (sandbox.Merge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.pull[sb.Key]
	delete(f.pull, sb.Key)
	return m, nil
}

func (f *fakeBases) BaseHead(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetches++
	return f.head, nil
}

func (f *fakeBases) Conflicts(_ context.Context, sb sandbox.Sandbox) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks = append(f.checks, sb.Key+"@"+f.head)
	if err := f.checkErr[sb.Key]; err != nil {
		return nil, err
	}
	return f.conflicts[sb.Key], nil
}

func (f *fakeBases) MergeBase(_ context.Context, sb sandbox.Sandbox) (sandbox.Merge, error) {
	f.mu.Lock()
	onMerge := f.onMerge
	f.mu.Unlock()
	if onMerge != nil {
		onMerge(sb.Key)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.merges = append(f.merges, sb.Key)
	if err := f.mergeErr[sb.Key]; err != nil {
		return sandbox.Merge{}, err
	}
	// Merged in, the branch no longer conflicts with this head.
	delete(f.conflicts, sb.Key)
	f.mergedAt[sb.Key] = f.head
	return sandbox.Merge{Tip: "tip-" + sb.Key, Base: f.head, Conflicts: f.left[sb.Key]}, nil
}

func (f *fakeBases) MergeBaseAgain(_ context.Context, sb sandbox.Sandbox, tip string) (sandbox.Merge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.again = append(f.again, sb.Key+"@"+f.head)
	f.mergedAt[sb.Key] = f.head
	return sandbox.Merge{Tip: tip, Base: f.head, Conflicts: f.againLeft[sb.Key], Files: f.againFiles[sb.Key]}, nil
}

// Unresolved reports the base as not merged once it moved past the head
// the branch last merged, as the real one does once afm fetched it.
func (f *fakeBases) Unresolved(_ context.Context, sb sandbox.Sandbox, tip string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tips = append(f.tips, tip)
	if err := f.resolveErr[sb.Key]; err != nil {
		return f.unresolved[sb.Key], err
	}
	if at, ok := f.mergedAt[sb.Key]; ok && at != f.head && f.unresolved[sb.Key] == nil {
		return nil, fmt.Errorf("sandbox %s: %w", sb.Key, sandbox.ErrBaseNotMerged)
	}
	return f.unresolved[sb.Key], nil
}

// CatchUp merges in what catchUp says the base brings, after which the
// branch has the base, as the real one does.
func (f *fakeBases) CatchUp(_ context.Context, sb sandbox.Sandbox) (sandbox.Merge, error) {
	f.mu.Lock()
	onCatchUp := f.onCatchUp
	f.mu.Unlock()
	if onCatchUp != nil {
		onCatchUp(sb.Key)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catchUps = append(f.catchUps, sb.Key)
	m := f.catchUp[sb.Key]
	delete(f.catchUp, sb.Key)
	return m, nil
}

// moveOn says what a CatchUp of key's branch merges in from now on.
func (f *fakeBases) moveOn(key string, m sandbox.Merge) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catchUp[key] = m
}

// DryCatchUp tries what CatchUp would merge in, recording nothing.
func (f *fakeBases) DryCatchUp(_ context.Context, sb sandbox.Sandbox) (sandbox.DryMerge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dries = append(f.dries, sb.Key)
	m := f.catchUp[sb.Key]
	return sandbox.DryMerge{Base: m.Base, Conflicts: m.Conflicts}, nil
}

func (f *fakeBases) Resolved(_ context.Context, sb sandbox.Sandbox, m sandbox.Merge) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tips = append(f.tips, m.Tip)
	return f.unresolved[sb.Key], f.resolveErr[sb.Key]
}

func (f *fakeBases) caughtUp() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.catchUps)
}

func (f *fakeBases) triedDry() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dries)
}

func (f *fakeBases) unresolvedTips() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.tips)
}

func (f *fakeBases) mergedAgain() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.again)
}

func (f *fakeBases) fetched() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetches
}

func (f *fakeBases) move(head string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head = head
}

func (f *fakeBases) checked(what string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.checks {
		if c == what {
			n++
		}
	}
	return n
}

func (f *fakeBases) mergedInto() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.merges)
}

// baseRig is a rig whose pull requests wait for a person to merge them,
// with a base branch at b1.
func baseRig(t *testing.T, keys ...string) (*rig, *fakeBases, *Scheduler) {
	t.Helper()
	r := newRig(t, keys...)
	r.shipper.autoMerge = false
	b := newBases("b1")
	s := r.scheduler(t, 1)
	s.d.Bases = b
	return r, b, s
}

// runBounded runs s until it finishes, failing the test rather than hanging
// if a pull request is left waiting for a merge nobody makes.
func runBounded(t *testing.T, s *Scheduler) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	err := s.Run(ctx)
	if ctx.Err() != nil {
		t.Fatalf("Run did not finish: a pull request still waits (%v)", err)
	}
	return err
}

func (r *rig) personMerges(t *testing.T, key string) {
	t.Helper()
	n, ok := r.shipper.prOf(key)
	if !ok {
		t.Fatalf("%s has no PR", key)
	}
	r.shipper.mu.Lock()
	r.shipper.merged[n] = true
	r.shipper.mu.Unlock()
}

func TestMovedBaseIsCheckedWithinOnePoll(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	done := runAsync(context.Background(), s)
	waitFor(t, "the open PR checked against b1", func() bool { return b.checked("DEV-1@b1") == 1 })

	b.move("b2")
	waitFor(t, "the open PR checked against b2", func() bool { return b.checked("DEV-1@b2") == 1 })
	passes(t, r, 5)
	if n := b.checked("DEV-1@b2"); n != 1 {
		t.Errorf("checked against an unmoved base %d times, want once", n)
	}
	if m := b.mergedInto(); len(m) != 0 {
		t.Errorf("merged the base into %v, want nothing while it merges cleanly", m)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestConflictingPRGetsTheBaseMergedIn(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	done := runAsync(context.Background(), s)
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	pr, _ := r.shipper.prOf("DEV-1")

	b.mu.Lock()
	b.conflicts["DEV-1"] = []string{"internal/a.go", "README.md"}
	b.left["DEV-1"] = []string{"internal/a.go", "README.md"}
	b.mu.Unlock()
	b.move("b2")
	waitFor(t, "the review gate again", func() bool {
		r.gate.mu.Lock()
		defer r.gate.mu.Unlock()
		return len(r.gate.inputs) == 2
	})
	waitFor(t, "the ticket back in review", func() bool { return r.ticket(t, "DEV-1").State == StateReview })

	if m := b.mergedInto(); !slices.Equal(m, []string{"DEV-1"}) {
		t.Errorf("merged the base into %v, want DEV-1", m)
	}
	r.builder.mu.Lock()
	resumes := slices.Clone(r.builder.resumes)
	r.builder.mu.Unlock()
	if len(resumes) != 1 || resumes[0].SessionID != "sess-DEV-1" || resumes[0].Dir != "/wt/DEV-1" {
		t.Fatalf("resumes = %+v, want the builder's own session in its worktree", resumes)
	}
	for _, want := range []string{"internal/a.go", "README.md", "origin/main", "never rebase"} {
		if !strings.Contains(resumes[0].Prompt, want) {
			t.Errorf("resume prompt %q does not name %q", resumes[0].Prompt, want)
		}
	}
	if got, _ := r.shipper.prOf("DEV-1"); got != pr {
		t.Errorf("PR = %d after the update, want the same PR %d", got, pr)
	}
	if got := r.ticket(t, "DEV-1").PR; got != pr {
		t.Errorf("store PR = %d, want %d", got, pr)
	}
	// Pushed again, so CI runs on the merge commit, and the worktree goes
	// again once it is ready.
	r.shipper.mu.Lock()
	pushes := r.shipper.publishes["DEV-1"]
	r.shipper.mu.Unlock()
	if pushes != 2 {
		t.Errorf("published %d times, want twice", pushes)
	}
	// The ticket is saved in review a step before its worktree goes, so wait
	// for the second teardown rather than read it at once.
	waitFor(t, "the worktree torn down again", func() bool { return len(r.sandboxes.readied()) >= 2 })
	if got := r.sandboxes.readied(); !slices.Equal(got, []string{"DEV-1", "DEV-1"}) {
		t.Errorf("torn down %v, want DEV-1 twice", got)
	}
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) != 1 || !strings.Contains(comments[0], "origin/main") || !strings.Contains(comments[0], "internal/a.go") {
		t.Errorf("comments = %q, want one telling the owner the base was merged in", comments)
	}

	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done", got)
	}
}

func TestBaseMergedInMustPassReviewAgain(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	b.conflicts["DEV-1"] = []string{"a.go"}
	r.gate.mu.Lock()
	r.gate.after = map[string]review.Outcome{"DEV-1": {Rounds: 2, Findings: []review.Finding{{Severity: review.MustFix, File: "a.go", Summary: "merge lost a case"}}}}
	r.gate.mu.Unlock()
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("state = %q, want stalled when review fails after the merge", got)
	}
	r.shipper.mu.Lock()
	pushes := r.shipper.publishes["DEV-1"]
	r.shipper.mu.Unlock()
	if pushes != 1 {
		t.Errorf("published %d times, want only the first: a failed review must not push", pushes)
	}
}

func TestUnresolvedConflictsStallWithTheFilesListed(t *testing.T) {
	t.Parallel()
	blocked := "```afm-report\n{\"status\":\"blocked\",\"summary\":\"both sides changed the schema\"}\n```"
	tests := []struct {
		name       string
		turn       turn
		unresolved []string
		want       []string
	}{
		{name: "files left in conflict", turn: turn{text: doneReport}, unresolved: []string{"a.go", "b.go"}, want: []string{"a.go", "b.go"}},
		{name: "builder reports blocked", turn: turn{text: blocked}, want: []string{"a.go", "b.go", "both sides changed the schema"}},
		{name: "builder fails", turn: turn{err: errors.New("agent failed: boom")}, unresolved: []string{"b.go"}, want: []string{"b.go", "boom"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, b, s := baseRig(t, "DEV-1")
			b.conflicts["DEV-1"] = []string{"a.go", "b.go"}
			b.left["DEV-1"] = []string{"a.go", "b.go"}
			b.unresolved["DEV-1"] = tt.unresolved
			// The first turn builds the ticket; the second is the resume.
			r.builder.scripts["DEV-1"] = []turn{{text: doneReport}, tt.turn}
			if err := runBounded(t, s); err != nil {
				t.Fatalf("Run: %v", err)
			}
			assertStalledNaming(t, r, tt.want)
		})
	}
}

// assertStalledNaming checks DEV-1 stalled with its worktree kept and one
// comment naming each of want and the recovery ref.
func assertStalledNaming(t *testing.T, r *rig, want []string) {
	t.Helper()
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("state = %q, want stalled", got)
	}
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) != 1 {
		t.Fatalf("comments = %q, want one stall", comments)
	}
	for _, w := range append(want, "refs/afm/recovery/DEV-1/1") {
		if !strings.Contains(comments[0], w) {
			t.Errorf("stall comment %q does not name %q", comments[0], w)
		}
	}
	if !slices.Equal(r.sandboxes.failedKeys(), []string{"DEV-1"}) {
		t.Errorf("recovery refs for %v, want the worktree kept for DEV-1", r.sandboxes.failedKeys())
	}
}

func TestAuthFailureResolvingConflictsStopsTheRun(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	b.conflicts["DEV-1"] = []string{"a.go"}
	b.left["DEV-1"] = []string{"a.go"}
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport}, {err: runtime.ErrAuth}}
	if err := runBounded(t, s); !errors.Is(err, runtime.ErrAuth) {
		t.Fatalf("Run = %v, want the auth failure", err)
	}
	// No builder can fix a login failure, so the stall is held at once.
	if tk := r.ticket(t, "DEV-1"); tk.State != StateHeld || tk.PR == 0 {
		t.Errorf("ticket = %+v, want held with its PR still open", tk)
	}
}
