package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeBlockerPRs gives the pull request GitHub has for each blocker it
// knows, and counts the reads.
type fakeBlockerPRs struct {
	mu    sync.Mutex
	prs   map[string]BlockerPR
	reads []string
}

func (f *fakeBlockerPRs) BlockerPR(_ context.Context, ticket, blocker string) (BlockerPR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, ticket+" "+blocker)
	if pr, ok := f.prs[blocker]; ok {
		return pr, nil
	}
	return BlockerPR{}, fmt.Errorf("%s: %w", blocker, store.ErrNotFound)
}

func mergedProducer() *fakeBlockerPRs {
	return &fakeBlockerPRs{prs: map[string]BlockerPR{
		"XY-4745": {Key: "XY-4745", Repo: "acme/orbit", PR: 12, State: "MERGED", MergeCommit: "528faeeb0123", URL: "https://github.com/acme/orbit/pull/12"},
	}}
}

// A ticket's QA and architect took a blocker in another repo for
// unmerged as nothing on the host showed its merge. QA is told the merged
// state GitHub gives each blocker in another repo; one with no pull request
// there is left out.
func TestQAIsToldABlockerInAnotherRepoMergedOnGitHub(t *testing.T) {
	t.Parallel()
	r := newRig(t, "XY-4743")
	r.tracker.link("XY-4743", "XY-4745", "XY-4800")
	r.blockerPRs = mergedProducer()

	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.gate.inputs) != 1 {
		t.Fatalf("%d reviews, want one", len(r.gate.inputs))
	}
	got := r.gate.inputs[0].Blockers
	for _, want := range []string{"XY-4745", "acme/orbit", "#12", "merged", "528faeeb0123", "GitHub"} {
		if !strings.Contains(got, want) {
			t.Errorf("QA's blockers brief lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "XY-4800") {
		t.Errorf("QA's blockers brief names a blocker with no pull request in another repo:\n%s", got)
	}
}

// The architect deciding a consumer's stall is told the same.
func TestAStallIsPutWithItsBlockersStateOnGitHub(t *testing.T) {
	t.Parallel()
	r, a := stallRig(t, plan.StallHold)
	r.tracker.link("DEV-1", "XY-4745")
	r.blockerPRs = mergedProducer()
	if err := finish(t, runAsync(context.Background(), r.brokered(t, 1, a))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	stalls := a.stallsSeen()
	if len(stalls) != 1 || !strings.Contains(stalls[0].Blockers, "XY-4745") || !strings.Contains(stalls[0].Blockers, "merged") {
		t.Errorf("stalls = %+v, want XY-4745's merge told", stalls)
	}
}

func TestABlockerBriefSaysEachState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pr   BlockerPR
		want string
	}{
		{BlockerPR{Key: "XY-1", Repo: "acme/orbit", PR: 3, State: "MERGED", MergeCommit: "abc"}, "XY-1 (acme/orbit): pull request #3 merged as abc"},
		{BlockerPR{Key: "XY-2", Repo: "acme/orbit", PR: 4, State: "OPEN"}, "XY-2 (acme/orbit): pull request #4 open, not merged"},
		{BlockerPR{Key: "XY-3", Repo: "acme/orbit", PR: 5, State: "CLOSED"}, "XY-3 (acme/orbit): pull request #5 closed without merging"},
	}
	for _, tt := range tests {
		if got := blockersBrief([]BlockerPR{tt.pr}); !strings.Contains(got, tt.want) {
			t.Errorf("brief = %q, want %q", got, tt.want)
		}
	}
	if blockersBrief(nil) != "" {
		t.Error("no blockers should add nothing")
	}
}
