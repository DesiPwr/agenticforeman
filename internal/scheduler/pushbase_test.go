package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// pushRig is a rig for DEV-1 whose base moves on while its builder works,
// bringing in moved.
func pushRig(t *testing.T, moved sandbox.Merge) (*rig, *fakeBases) {
	t.Helper()
	r := newRig(t, "DEV-1")
	b := newBases("b1")
	r.builder.onStart = func(key string) { b.moveOn(key, moved) }
	return r, runPushRig(t, r, b)
}

// refusedRig is a rig for DEV-1 whose base moves on cleanly while its
// builder works, and whose push the repo's hook refuses as refusal. The
// base then moves on again, bringing in conflicts, and the hook lets the
// next push through, unless always, when it refuses every push.
func refusedRig(t *testing.T, conflicts []string, refusal error, always bool) (*rig, *fakeBases) {
	t.Helper()
	r := newRig(t, "DEV-1")
	b := newBases("b1")
	r.builder.onStart = func(key string) { b.moveOn(key, sandbox.Merge{Tip: "t1", Base: "b2"}) }
	r.shipper.publishErr["DEV-1"] = refusal
	r.shipper.onRefused = func(key string) {
		if !always {
			b.moveOn(key, sandbox.Merge{Tip: "t1", Base: "b3", Conflicts: conflicts})
			delete(r.shipper.publishErr, key)
		}
	}
	return r, runPushRig(t, r, b)
}

func runPushRig(t *testing.T, r *rig, b *fakeBases) *fakeBases {
	t.Helper()
	s := r.scheduler(t, 1)
	s.d.Bases = b
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return b
}

func (r *rig) publishesOf(key string) int {
	r.shipper.mu.Lock()
	defer r.shipper.mu.Unlock()
	return r.shipper.publishes[key]
}

// errHookRefused is the refusal of a repo's pre-push hook.
var errHookRefused = fmt.Errorf("ship DEV-1: push afm/dev-1: %w: sonar failed: the change does not merge cleanly into origin/staging",
	github.ErrNotMergeable)

// Staging moved while the ticket was built,
// and its push went out on a branch that conflicted with it. afm now tries
// the merge of the base's newest commit before it pushes; a conflict is
// merged in and goes to the builder to resolve, and only then is the
// branch pushed.
func TestABaseThatConflictsIsMergedAndResolvedBeforeThePush(t *testing.T) {
	t.Parallel()
	r, b := pushRig(t, sandbox.Merge{Tip: "t1", Base: "b2", Conflicts: []string{"data-table.tsx"}})
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Fatalf("DEV-1 = %s, want done", tk.State)
	}
	if got := b.caughtUp(); !slices.Equal(got, []string{"DEV-1", "DEV-1"}) {
		t.Errorf("catch-ups = %v, want one as the build began and one before the push", got)
	}
	prompts := r.resumes()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "conflicts in: data-table.tsx") {
		t.Errorf("resume prompts = %q, want one fix round resolving data-table.tsx", prompts)
	}
	m := baseMergesOf(t, r, "DEV-1")
	if len(m) != 1 || !slices.Equal(m[0].Conflicts, []string{"data-table.tsx"}) || !strings.Contains(m[0].Reason, "before the push") || !m[0].Reviewed {
		t.Errorf("base merges = %+v, want one before the push, with its conflicts, reviewed again", m)
	}
	if n := r.publishesOf("DEV-1"); n != 1 {
		t.Errorf("publishes = %d, want 1", n)
	}
}

// A base that merges cleanly is left for the merge line to bring in, so
// the branch is pushed as it is.
func TestABaseThatMergesCleanlyIsLeftForTheMergeLine(t *testing.T) {
	t.Parallel()
	r, b := pushRig(t, sandbox.Merge{Tip: "t1", Base: "b2"})
	if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
		t.Fatalf("DEV-1 = %s, want done", tk.State)
	}
	if got := b.caughtUp(); !slices.Equal(got, []string{"DEV-1"}) {
		t.Errorf("catch-ups = %v, want only the one as the build began", got)
	}
	if m := baseMergesOf(t, r, "DEV-1"); len(m) != 0 {
		t.Errorf("base merges = %+v, want none", m)
	}
}

// A push the repo's pre-push hook refuses as not merging cleanly into the
// base is handled as a conflicting dry merge is: the base is merged in, a
// conflict goes to the builder, and the branch is pushed again, rather
// than the ticket stalling with the hook's whole log.
func TestAPushRefusedAsNotMergingCleanlyMergesTheBase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		conflicts []string
		prompts   int
	}{
		{name: "clean", prompts: 0},
		{name: "conflicting", conflicts: []string{"provenance.json"}, prompts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, b := refusedRig(t, tt.conflicts, errHookRefused, false)
			if tk := r.ticket(t, "DEV-1"); tk.State != StateDone {
				t.Fatalf("DEV-1 = %s, want done", tk.State)
			}
			if got := b.caughtUp(); len(got) != 2 {
				t.Errorf("catch-ups = %v, want one as the build began and one after the refused push", got)
			}
			if got := len(r.resumes()); got != tt.prompts {
				t.Errorf("resumes = %d, want %d", got, tt.prompts)
			}
			m := baseMergesOf(t, r, "DEV-1")
			if len(m) != 1 || !strings.Contains(m[0].Reason, "does not merge cleanly") {
				t.Errorf("base merges = %+v, want one saying the push was refused", m)
			}
		})
	}
}

// A stall reason built from any command's output, not only git push's,
// reaches the ticket with its colour codes gone.
func TestAStallReasonHasNoColourCodes(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.shipper.publishErr["DEV-1"] = errors.New("hook said: \x1b[31mERROR\x1b[0m lint failed\x1b]8;;https://x\x07")
	s := r.scheduler(t, 1)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	comments := strings.Join(r.tracker.commentsOn("DEV-1"), "\n")
	if strings.Contains(comments, "\x1b") || !strings.Contains(comments, "hook said: ERROR lint failed") {
		t.Errorf("comments = %q, want the stall reason with no colour codes", comments)
	}
}

// A push refused again once the base is merged in stalls the ticket, its
// reason the hook's lines that say why.
func TestAPushRefusedAgainAfterTheMergeStalls(t *testing.T) {
	t.Parallel()
	r, _ := refusedRig(t, nil, errHookRefused, true)
	if tk := r.ticket(t, "DEV-1"); tk.State != StateStalled {
		t.Fatalf("DEV-1 = %s, want stalled", tk.State)
	}
	comments := strings.Join(r.tracker.commentsOn("DEV-1"), "\n")
	if !strings.Contains(comments, "does not merge cleanly into origin/staging") {
		t.Errorf("comments = %s, want the stall to say the hook's reason", comments)
	}
}
