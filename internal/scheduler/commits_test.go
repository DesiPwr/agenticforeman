package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/commitcheck"
)

// fakeCommits undoes refused commits and reads trees from a script: the
// tree before each undo, then the tree once the builder commits again.
type fakeCommits struct {
	mu     sync.Mutex
	trees  []string
	undone []*commitcheck.Refused
}

func (f *fakeCommits) Undo(_ context.Context, _, _ string, r *commitcheck.Refused) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.undone = append(f.undone, r)
	return nil
}

func (f *fakeCommits) Tree(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.trees) == 0 {
		return "", errors.New("no tree scripted")
	}
	t := f.trees[0]
	f.trees = f.trees[1:]
	return t, nil
}

const commitTemplate = "{type}({scope}): {summary} ({KEY})"

func refusedWip() error {
	return fmt.Errorf("ship DEV-1: %w", &commitcheck.Refused{Key: "DEV-1", Template: commitTemplate, Subjects: []string{"wip"}})
}

// refuseUntilResumed has the push refused for its commit subjects until the
// builder is resumed refusals times.
func (r *rig) refuseUntilResumed(refusals int) {
	resumed := 0
	r.shipper.publishErr["DEV-1"] = refusedWip()
	r.builder.onResume = func(string) {
		r.shipper.mu.Lock()
		defer r.shipper.mu.Unlock()
		if resumed++; resumed >= refusals {
			delete(r.shipper.publishErr, "DEV-1")
		}
	}
}

func TestARefusedCommitSubjectGoesBackToTheBuilderThenIsPushed(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.refuseUntilResumed(1)
	s := r.scheduler(t, 1)
	commits := &fakeCommits{trees: []string{"t1", "t1"}}
	s.d.Commits = commits
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(commits.undone) != 1 {
		t.Errorf("undone %d times, want once", len(commits.undone))
	}
	if len(r.builder.resumes) != 1 {
		t.Fatalf("resumes = %+v, want one", r.builder.resumes)
	}
	for _, want := range []string{`"wip"`, commitTemplate, "staged"} {
		if p := r.builder.resumes[0].Prompt; !strings.Contains(p, want) {
			t.Errorf("the builder's prompt lacks %q:\n%s", want, p)
		}
	}
	if got := r.ticket(t, "DEV-1").State; got != StateDone {
		t.Errorf("DEV-1 = %q, want pushed once the subjects were rewritten", got)
	}
}

func TestACommitRewriteThatFailsStallsTheTicketUnpushed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		refusals int
		trees    []string
		resumes  int
	}{
		{name: "the rewrite changed files", refusals: 1, trees: []string{"t1", "t2"}, resumes: 1},
		{name: "refused every round", refusals: 99, trees: []string{"t1", "t1", "t1", "t1"}, resumes: commitRounds},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, "DEV-1")
			r.refuseUntilResumed(tt.refusals)
			s := r.scheduler(t, 1)
			s.d.Commits = &fakeCommits{trees: tt.trees}
			if err := finish(t, runAsync(context.Background(), s)); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := r.ticket(t, "DEV-1").State; got != StateStalled {
				t.Errorf("DEV-1 = %q, want stalled", got)
			}
			if len(r.builder.resumes) != tt.resumes {
				t.Errorf("%d resumes, want %d", len(r.builder.resumes), tt.resumes)
			}
			if r.shipper.publishes["DEV-1"] != 0 {
				t.Error("a refused branch was pushed")
			}
		})
	}
}

func TestWithNoWayToRewriteARefusedCommitTheTicketStalls(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.refuseUntilResumed(1)
	s := r.scheduler(t, 1)
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1").State; got != StateStalled {
		t.Errorf("DEV-1 = %q, want stalled", got)
	}
	if len(r.builder.resumes) != 0 {
		t.Errorf("resumes = %d, want none", len(r.builder.resumes))
	}
}
