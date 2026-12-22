package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// conflictAfterBuild runs s, then moves the base so DEV-1's open pull
// request conflicts in files, and returns once the review gate ran again
// and the ticket is back in review, having merged it and ended the run.
func conflictAfterBuild(t *testing.T, r *rig, b *fakeBases, s *Scheduler, files ...string) {
	t.Helper()
	done := runAsync(context.Background(), s)
	waitFor(t, "the PR", func() bool { _, ok := r.shipper.prOf("DEV-1"); return ok })
	b.mu.Lock()
	b.conflicts["DEV-1"] = files
	b.left["DEV-1"] = files
	b.mu.Unlock()
	b.move("b2")
	waitFor(t, "the review gate again", func() bool {
		r.gate.mu.Lock()
		defer r.gate.mu.Unlock()
		return len(r.gate.inputs) == 2
	})
	waitFor(t, "the ticket back in review", func() bool { return r.ticket(t, "DEV-1").State == StateReview })
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func (f *fakeBuilder) turnsSent() (starts, resumes []runtime.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts), slices.Clone(f.resumes)
}

// stillUnmerged makes the nth resume leave turns[n] unmerged.
func stillUnmerged(r *rig, b *fakeBases, turns ...[]string) {
	n := 0
	r.builder.onResume = func(key string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if n < len(turns) {
			b.unresolved[key] = turns[n]
		}
		n++
	}
}

func TestAConflictWithNoSessionGetsANewBuilder(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	r.builder.scripts["DEV-1"] = []turn{{text: doneReport, noSession: true}}
	conflictAfterBuild(t, r, b, s, "a.go")

	starts, resumes := r.builder.turnsSent()
	if len(starts) != 2 || len(resumes) != 0 {
		t.Fatalf("starts = %d, resumes = %d; want a new builder for the merge", len(starts), len(resumes))
	}
	got := starts[1]
	if got.Dir != "/wt/DEV-1" || got.SessionID != "" || got.Brief == "" {
		t.Errorf("new builder = %+v, want one in the ticket's worktree with the brief", got)
	}
	for _, want := range []string{"a.go", "origin/main", "never rebase", "Ticket DEV-1"} {
		if !strings.Contains(got.Prompt, want) {
			t.Errorf("prompt %q does not name %q", got.Prompt, want)
		}
	}
}

func TestASecondResolveTurnFinishesAPartialMerge(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	stillUnmerged(r, b, []string{"b.json"}, nil)
	conflictAfterBuild(t, r, b, s, "a.md", "b.json")

	_, resumes := r.builder.turnsSent()
	if len(resumes) != 2 {
		t.Fatalf("resumes = %d, want a second resolve turn", len(resumes))
	}
	if p := resumes[1].Prompt; !strings.Contains(p, "b.json") || strings.Contains(p, "a.md") {
		t.Errorf("second prompt %q, want exactly the file still unmerged", p)
	}
	if resumes[1].SessionID != "sess-DEV-1" {
		t.Errorf("second turn's session = %q, want the builder's own", resumes[1].SessionID)
	}
}

func TestFilesLeftAfterTwoResolveTurnsHoldTheTicket(t *testing.T) {
	t.Parallel()
	r, b, s := baseRig(t, "DEV-1")
	b.conflicts["DEV-1"] = []string{"a.md", "b.json"}
	b.left["DEV-1"] = []string{"a.md", "b.json"}
	stillUnmerged(r, b, []string{"b.json"}, []string{"b.json"})
	if err := runBounded(t, s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, resumes := r.builder.turnsSent(); len(resumes) != 2 {
		t.Errorf("resumes = %d, want two resolve turns and no more", len(resumes))
	}
	assertStalledNaming(t, r, []string{"in b.json: files are still in conflict after two resolve turns"})
}

func TestAResolveThatNeverRanSaysWhy(t *testing.T) {
	t.Parallel()
	boom := errors.New("agent failed: boom")
	tests := []struct {
		name  string
		turns []turn
		want  string
	}{
		{
			name:  "no session and none would start",
			turns: []turn{{text: doneReport, noSession: true}, {err: boom, noSession: true}},
			want:  "no builder session to resume, and a new builder failed: agent failed: boom",
		},
		{name: "builder failed", turns: []turn{{text: doneReport}, {err: boom}}, want: "builder failed: agent failed: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, b, s := baseRig(t, "DEV-1")
			b.conflicts["DEV-1"] = []string{"a.go"}
			b.left["DEV-1"] = []string{"a.go"}
			b.unresolved["DEV-1"] = []string{"a.go"}
			r.builder.scripts["DEV-1"] = tt.turns
			if err := runBounded(t, s); err != nil {
				t.Fatalf("Run: %v", err)
			}
			assertStalledNaming(t, r, []string{tt.want})
		})
	}
}
