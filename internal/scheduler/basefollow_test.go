package scheduler

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// moveBaseDuringReviews moves the base to a new head as each of DEV-1's
// reviews listed in runs begins: the first review is the build's, the
// second the first base merge's.
func moveBaseDuringReviews(r *rig, b *fakeBases, runs map[int]string) {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	r.gate.onRun = func(key string, run int) {
		if head, ok := runs[run]; ok && key == "DEV-1" {
			b.move(head)
		}
	}
}

func (r *rig) baseMerges(t *testing.T) []BaseMerge {
	t.Helper()
	evs, err := r.store.ListSubjectEvents(context.Background(), r.runID, "DEV-1", BaseMergeEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return BaseMerges(evs)
}

// published is how many times DEV-1 was pushed.
func (r *rig) published() int {
	r.shipper.mu.Lock()
	defer r.shipper.mu.Unlock()
	return r.shipper.publishes["DEV-1"]
}

// reviews is how many times DEV-1 went through the review gate.
func (r *rig) reviews() int {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	return r.gate.runs["DEV-1"]
}

// builderTurns is how many times a builder was started and resumed.
func (r *rig) builderTurns() (int, int) {
	r.builder.mu.Lock()
	defer r.builder.mu.Unlock()
	return len(r.builder.starts), len(r.builder.resumes)
}

// mergeAndFinish has a person merge DEV-1's pull request and checks the run
// ends with it done.
func mergeAndFinish(t *testing.T, r *rig, done chan error) {
	t.Helper()
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("state = %q, want done", got)
	}
}

func TestBaseMovingDuringTheFixTurnsIsMergedAgainBeforeThePush(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   []string // what the second merge changes
		left    []string // what it leaves in conflict
		reviews int
		resumes int
	}{
		{name: "a clean merge that changed files is reviewed again", files: []string{"docs/a.md"}, reviews: 3, resumes: 1},
		{name: "a clean merge that changed nothing is not", reviews: 2, resumes: 1},
		{name: "a merge with conflicts goes to the builder", left: []string{"a.go"}, reviews: 3, resumes: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, b, s := baseRig(t, "DEV-1")
			b.conflictOn("a.go")
			b.againFiles["DEV-1"], b.againLeft["DEV-1"] = tt.files, tt.left
			moveBaseDuringReviews(r, b, map[int]string{2: "b2"})
			done := runAsync(context.Background(), s)
			waitFor(t, "the pull request updated", func() bool { return r.published() == 2 })
			waitFor(t, "the ticket back in review", func() bool { return r.ticket(t, "DEV-1").State == StateReview })

			if got := b.mergedAgain(); !slices.Equal(got, []string{"DEV-1@b2"}) {
				t.Errorf("merged again %v, want once, the moved base b2", got)
			}
			if n := r.reviews(); n != tt.reviews {
				t.Errorf("reviewed %d times, want %d", n, tt.reviews)
			}
			if starts, resumes := r.builderTurns(); resumes != tt.resumes || starts != 1 {
				t.Errorf("builder started %d and resumed %d times, want 1 and %d", starts, resumes, tt.resumes)
			}
			want := []BaseMerge{
				{Merge: 1, Base: "b1", Conflicts: []string{"a.go"}, Reviewed: true},
				{Merge: 2, Base: "b2", Conflicts: tt.left, Files: tt.files, Reviewed: tt.reviews == 3},
			}
			if got := r.baseMerges(t); !slices.EqualFunc(got, want, sameMerge) {
				t.Errorf("base merges = %+v, want %+v", got, want)
			}
			mergeAndFinish(t, r, done)
		})
	}
}

// sameMerge compares two base merges, leaving out when they were made.
func sameMerge(a, b BaseMerge) bool {
	return a.Merge == b.Merge && a.Base == b.Base && a.Reviewed == b.Reviewed &&
		slices.Equal(a.Conflicts, b.Conflicts) && slices.Equal(a.Files, b.Files)
}

func TestBaseThatKeepsMovingStallsAndIsRetriedByMergingIt(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	b.conflictOn("a.go")
	b.againFiles["DEV-1"] = []string{"docs/a.md"}
	// Each of the update's three merges is overtaken during its review; the
	// retry's merge is not.
	moveBaseDuringReviews(r, b, map[int]string{2: "b2", 3: "b3", 4: "b4"})
	done := runAsync(context.Background(), s)
	waitFor(t, "the retry's push", func() bool { return r.published() == 2 })
	waitFor(t, "the ticket back in review", func() bool { return r.ticket(t, "DEV-1").State == StateReview })
	mergeAndFinish(t, r, done)

	if got := b.mergedAgain(); !slices.Equal(got, []string{"DEV-1@b2", "DEV-1@b3", "DEV-1@b4"}) {
		t.Errorf("merged again %v, want b2 and b3 in the update, then b4 in the retry", got)
	}
	if starts, _ := r.builderTurns(); starts != 1 {
		t.Errorf("builder started %d times, want no new builder for the retry", starts)
	}
	comments := r.tracker.commentsOn("DEV-1")
	if len(comments) < 2 || !strings.Contains(comments[0], ErrBaseMoving.Error()) {
		t.Fatalf("comments = %q, want the stall naming the moving base, then the retry", comments)
	}
	if st, why := r.stallState(t); st != StallRetried || !strings.Contains(why, "merges it again") {
		t.Errorf("stall = %q (%q), want retried by merging the base", st, why)
	}
}
