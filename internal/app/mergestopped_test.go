package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DEV-31 waits on DEV-28 for the file they both change. DEV-28's run
// stopped before it saw #8 merge, so its row stays interrupted. While #8 is
// open the wait names it and its GitHub state; once GitHub merged it, DEV-28
// holds nothing and DEV-31's draft is marked ready, and the sweep records
// DEV-28 merged, whatever its run's state.
func TestAStoppedRunsMergedPullRequestHoldsNothing(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateInterrupted, Branch: "afm/dev-28", PR: 8})
	h.prs.set(func(p *fakePRs) { p.files[10] = []string{"f8.go"} })
	h.poll(t)
	const want = "ci: waits on DEV-28 (#8 open on GitHub), which stepped out of the merge line (interrupted): they change the same file f8.go"
	if r := reasons(t, h.backendFixture); r["DEV-31"] != want {
		t.Fatalf("DEV-31 = %q, want %q", r["DEV-31"], want)
	}

	h.prs.set(func(p *fakePRs) {
		pr := p.pulls[8]
		pr.State, pr.MergeCommit = github.Merged, "m8"
		p.pulls[8] = pr
	})
	h.poll(t)
	// DEV-32, free of both, went first while DEV-31 waited.
	wantLine(t, h.backendFixture, []int{11, 10}, nil)
	if r := reasons(t, h.backendFixture); strings.Contains(r["DEV-31"], "DEV-28") {
		t.Errorf("DEV-31 = %q, want no wait on DEV-28, whose pull request merged", r["DEV-31"])
	}

	merges := &fakeMerges{found: map[string][]github.MergedPull{"head afm/dev-28": {{Number: 8, URL: "https://github.com/o/r/pull/8",
		Head: "afm/dev-28", MergeCommit: "m8", MergedAt: time.Now().Add(time.Hour)}}}}
	h.b.cfg.Merges = func(string) (mergeFinder, error) { return merges, nil }
	h.b.cfg.Mover = func() (ticketMover, error) { return &fakeMover{status: map[string]string{}}, nil }
	if err := h.b.noticeMerges(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := h.st.GetTicket(context.Background(), h.run.ID, "DEV-28")
	if err != nil || got.State != scheduler.StateDone {
		t.Errorf("DEV-28 = %+v, %v; want it recorded merged", got, err)
	}
}

// A stopped run's ticket whose pull request GitHub closed unmerged holds
// nothing either: it will never merge.
func TestAStoppedRunsClosedPullRequestHoldsNothing(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateInterrupted, Branch: "afm/dev-28", PR: 8})
	h.prs.set(func(p *fakePRs) {
		p.files[10] = []string{"f8.go"}
		pr := p.pulls[8]
		pr.State = github.Closed
		p.pulls[8] = pr
	})
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"})
}
