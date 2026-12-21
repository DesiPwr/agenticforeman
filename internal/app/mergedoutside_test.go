package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// writerFixture is the line where DEV-28's green draft #8 uses the
// chargeback contract DEV-31 writes, DEV-31 in state in the fixture's run,
// and DEV-32 free of both.
func writerFixture(t *testing.T, state string) *hookFixture {
	t.Helper()
	ticket := func(k string) plan.Ticket {
		tk := chargeback(nil)(k)
		if k == "DEV-32" {
			tk.DependsOn = nil
		}
		return tk
	}
	h := planLineFixture(t, pack.MergeInOrder, ticket, map[string]bool{"chargeback": true}, []string{"DEV-31", "DEV-28", "DEV-32"})
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	setTicket(t, h, store.Ticket{Key: "DEV-31", State: state, Branch: "afm/dev-31", PR: 10})
	return h
}

// outsideCommit is the commit mergeOutside merges as.
const outsideCommit = "c05826c"

// mergeOutside merges DEV-31's pull request #10 on GitHub as
// outsideCommit, as a person does with gh pr merge, outside afm.
func mergeOutside(h *hookFixture) {
	h.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.State, pr.Draft, pr.MergeCommit = github.Merged, false, outsideCommit
		p.pulls[10] = pr
	})
}

// A contract writer's pull request merged on GitHub outside afm, as with gh
// pr merge: afm records the merge with its commit on its next poll, its
// consumer's green draft is marked ready, and afm merge on the consumer goes
// ahead. The writer is still in review, no poll of its run having seen the
// merge; done by its run's poll, which records no merge; or done, and resumed
// with no pull request in a newer run.
func TestAContractWriterMergedOutsideAfmNoLongerHoldsItsConsumer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, state string
		resumed     bool
	}{
		{name: "in review", state: scheduler.StateReview},
		{name: "done by its run", state: scheduler.StateDone},
		{name: "resumed in a newer run", state: scheduler.StateDone, resumed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := writerFixture(t, tt.state)
			h.b.cfg.Mover = func() (ticketMover, error) { return &fakeMover{status: map[string]string{}}, nil }
			if tt.resumed {
				takeUpInNewerRun(t, h, scheduler.StateResumed)
			}
			mergeOutside(h)
			if err := h.b.noticePRMerges(context.Background()); err != nil {
				t.Fatal(err)
			}
			h.poll(t)
			if got := mergedAs(dev31Merges(t, h.backendFixture)); got != outsideCommit {
				t.Errorf("DEV-31's recorded merge commit = %q, want %s", got, outsideCommit)
			}
			wantFreed(t, h)
			wantAfmMerges(t, h)
		})
	}
}

// wantFreed fails unless DEV-28's draft #8 was marked ready and waits on
// DEV-31 no more.
func wantFreed(t *testing.T, h *hookFixture) {
	t.Helper()
	if got := readiedOf(h.backendFixture); !slices.Contains(got, 8) {
		t.Fatalf("marked ready %v, want #8, whose only wait merged", got)
	}
	if r := reasons(t, h.backendFixture); strings.Contains(r["DEV-28"], "DEV-31") {
		t.Errorf("DEV-28 = %q, want no wait on DEV-31", r["DEV-28"])
	}
}

// takeUpInNewerRun records DEV-31 in state, with no pull request, in a run
// newer than h's, as a resume or a rebuild does.
func takeUpInNewerRun(t *testing.T, h *hookFixture, state string) {
	t.Helper()
	ctx := context.Background()
	r, err := h.st.CreateRun(ctx, store.Run{Epic: fixtureEpic, StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-31", State: state}); err != nil {
		t.Fatal(err)
	}
}

// wantAfmMerges approves #8 and fails unless afm merge's check of DEV-28
// finds it ready and afm merge merges it.
func wantAfmMerges(t *testing.T, h *hookFixture) {
	t.Helper()
	ctx := context.Background()
	approvePR(h, 8)
	check, err := h.b.MergeCheck(ctx, api.Latest, "DEV-28", "")
	if err != nil {
		t.Fatal(err)
	}
	if !check.Ready {
		t.Fatalf("afm merge's check of DEV-28 = %+v, want it ready", check)
	}
	if _, err := h.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{By: "ann"}); err != nil {
		t.Fatalf("afm merge DEV-28: %v", err)
	}
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if !slices.Equal(h.prs.merges, []int{8}) {
		t.Errorf("merged %v, want #8", h.prs.merges)
	}
}

// A writer in another repo, so not in the consumer's line, whose pull
// request GitHub merged before afm recorded anything, holds nothing: the
// line reads its state from GitHub.
func TestAWriterInAnotherRepoMergedOnGitHubHoldsNothing(t *testing.T) {
	t.Parallel()
	h := writerFixture(t, scheduler.StateReview)
	setTicket(t, h, store.Ticket{Key: "DEV-31", State: scheduler.StateReview, Branch: "afm/dev-31", PR: 10, Repo: "o/other"})
	mergeOutside(h)
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Contains(got, 8) {
		t.Fatalf("marked ready %v, want #8, whose only wait merged", got)
	}
	approvePR(h, 8)
	check, err := h.b.MergeCheck(context.Background(), api.Latest, "DEV-28", "")
	if err != nil {
		t.Fatal(err)
	}
	if !check.Ready {
		t.Errorf("afm merge's check of DEV-28 = %+v, want it ready", check)
	}
}

// afm merge never refuses a consumer for a writer built in another run whose
// pull request GitHub merged, though the tracker does not say done yet.
func TestAfmMergeGoesAheadOnAWriterMergedInAnotherRun(t *testing.T) {
	t.Parallel()
	h := writerFixture(t, scheduler.StateReview)
	r := consumerInAnotherRun(t, h)
	mergeOutside(h)
	if _, err := h.b.Merge(context.Background(), api.RunRef(r.ID), "DEV-60", api.MergeOptions{By: "ann"}); err != nil {
		t.Fatalf("afm merge DEV-60: %v", err)
	}
}

// The writer resumed, with no pull request, in the consumer's own newer run
// while its older run's pull request merged: afm merge goes ahead, as the
// merge line does, whether the older run recorded the merge or only GitHub
// has it.
func TestAfmMergeGoesAheadOnAWriterResumedInTheConsumersRun(t *testing.T) {
	t.Parallel()
	for _, state := range []string{scheduler.StateReview, scheduler.StateDone} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			h := writerFixture(t, state)
			r := consumerInAnotherRun(t, h)
			if err := h.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-31", State: scheduler.StateResumed}); err != nil {
				t.Fatal(err)
			}
			mergeOutside(h)
			if _, err := h.b.Merge(ctx, api.RunRef(r.ID), "DEV-60", api.MergeOptions{By: "ann"}); err != nil {
				t.Fatalf("afm merge DEV-60: %v", err)
			}
		})
	}
}

// While a writer built in another run is open, afm merge refuses its
// consumer naming the writer's pull request as GitHub has it.
func TestAfmMergeRefusalNamesAnotherRunsWriterPullRequest(t *testing.T) {
	t.Parallel()
	h := writerFixture(t, scheduler.StateReview)
	r := consumerInAnotherRun(t, h)
	_, err := h.b.Merge(context.Background(), api.RunRef(r.ID), "DEV-60", api.MergeOptions{By: "ann"})
	const want = "DEV-31 produces chargeback and has not merged (#10 open on GitHub)"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("afm merge DEV-60: err = %v, want a refusal saying %q", err, want)
	}
}

// consumerInAnotherRun is a run newer than h's whose DEV-60, approved and
// green as #12, uses the chargeback contract DEV-31 writes in h's run; the
// tracker does not have DEV-31 done.
func consumerInAnotherRun(t *testing.T, h *hookFixture) store.Run {
	t.Helper()
	ctx := context.Background()
	h.b.cfg.Tracker = func() (ticketGetter, error) {
		return &fakeMover{status: map[string]string{"DEV-31": "In Review"}}, nil
	}
	r, err := h.st.CreateRun(ctx, store.Run{Epic: fixtureEpic, StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-31", Produces: []string{"chargeback"}}, {Key: "DEV-60", Consumes: []string{"chargeback"}},
	}, map[string]bool{"chargeback": true})
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := h.st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-60", State: scheduler.StateReview, Branch: "afm/dev-60", PR: 12}); err != nil {
		t.Fatal(err)
	}
	h.prs.set(func(f *fakePRs) {
		f.pulls[12] = github.Pull{Number: 12, State: github.Open, HeadSHA: "sha12", BaseRef: "main", Author: "afm-bot",
			URL: "https://github.com/o/r/pull/12", MergeState: "clean"}
		f.files[12] = []string{"f12.go"}
		f.contains["sha12"] = []string{"t1"}
	})
	approvePR(h, 12)
	return r
}

// The tracker is moved to done only for the ticket's newest row: an old
// run's review row whose pull request merged long ago, of a ticket a newer
// run has taken up again, records the merge in its own run but never moves
// the live ticket to done.
func TestAMergeOnAStaleRowLeavesTheTrackerAlone(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		newer bool
		moves []string
	}{
		{name: "newest row", moves: []string{"DEV-31 to Done"}},
		{name: "a newer run rebuilds it", newer: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := writerFixture(t, scheduler.StateReview)
			mover := &fakeMover{status: map[string]string{}}
			h.b.cfg.Mover = func() (ticketMover, error) { return mover, nil }
			if tt.newer {
				takeUpInNewerRun(t, h, scheduler.StateBuilding)
			}
			mergeOutside(h)
			if err := h.b.noticePRMerges(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := mergedAs(dev31Merges(t, h.backendFixture)); got != outsideCommit {
				t.Errorf("old run's recorded merge commit = %q, want %s", got, outsideCommit)
			}
			wantMoves(t, mover, tt.moves)
		})
	}
}

// wantMoves fails unless the tracker made exactly moves, and commented
// only alongside a move.
func wantMoves(t *testing.T, mover *fakeMover, moves []string) {
	t.Helper()
	mover.mu.Lock()
	defer mover.mu.Unlock()
	if !slices.Equal(mover.moves, moves) || (len(moves) == 0 && len(mover.comments) != 0) {
		t.Errorf("tracker moves %q, comments %q; want moves %q", mover.moves, mover.comments, moves)
	}
}

// A merge afm already recorded is not recorded again, and a pull request
// still open records nothing.
func TestOnlyAnUnrecordedMergeIsRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := writerFixture(t, scheduler.StateReview)
	h.b.cfg.Mover = func() (ticketMover, error) { return &fakeMover{status: map[string]string{}}, nil }
	if err := h.b.noticePRMerges(ctx); err != nil {
		t.Fatal(err)
	}
	if evs := dev31Merges(t, h.backendFixture); len(evs) != 0 {
		t.Fatalf("open #10: events %+v, want none", evs)
	}
	mergeOutside(h)
	for range 2 {
		if err := h.b.noticePRMerges(ctx); err != nil {
			t.Fatal(err)
		}
	}
	evs := dev31Merges(t, h.backendFixture)
	if len(evs) != 1 || evs[0].Kind != EventMergeNoticed {
		t.Fatalf("events %+v, want one merge_noticed", evs)
	}
	got, err := h.st.GetTicket(ctx, h.run.ID, "DEV-31")
	if err != nil || got.State != scheduler.StateDone {
		t.Errorf("DEV-31 = %+v, %v; want done", got, err)
	}
}

// While the writer's pull request is open, the consumer's wait names its
// state as read from GitHub, and afm merge refuses saying so.
func TestAWaitOnAWriterNamesItsPullRequestState(t *testing.T) {
	t.Parallel()
	h := writerFixture(t, scheduler.StateReview)
	h.poll(t)
	const want = "DEV-31 (#10 open on GitHub), which writes the chargeback contract it uses: it merges after it"
	if r := reasons(t, h.backendFixture); !strings.Contains(r["DEV-28"], want) {
		t.Errorf("DEV-28 = %q, want it to say %q", r["DEV-28"], want)
	}
	check, err := h.b.MergeCheck(context.Background(), api.Latest, "DEV-28", "")
	if err != nil {
		t.Fatal(err)
	}
	if check.Ready || !slices.ContainsFunc(check.Waits, func(w string) bool { return strings.Contains(w, want) }) {
		t.Errorf("afm merge's check of DEV-28 = %+v, want it refused saying %q", check, want)
	}
}

// approvePR approves pull request n on GitHub, cleanly mergeable.
func approvePR(h *hookFixture, n int) {
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[n] = "APPROVED"
		pr := p.pulls[n]
		pr.MergeState = "clean"
		p.pulls[n] = pr
	})
}

// dev31Merges are DEV-31's merge events in f's run.
func dev31Merges(t *testing.T, f *backendFixture) []store.Event {
	t.Helper()
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-31", mergeKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}
