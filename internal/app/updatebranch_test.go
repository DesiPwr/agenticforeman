package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// onConflictFixture is baseFixture with the pack's update_branch
// "on_conflict" and main moved on to t2, so both pull requests are behind
// it by one commit.
func onConflictFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := baseFixture(t)
	f.b.cfg.Pack.Review.UpdateBranch = pack.UpdateOnConflict
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	return f
}

// With on_conflict, a green, approved pull request behind its base that
// merges cleanly merges as it is: no branch update, no CI run again, and
// the event log says it merged behind. The other open pull request is not
// brought up to date after it either.
func TestOnConflictABehindCleanApprovedPullRequestMergesWithoutAnUpdate(t *testing.T) {
	t.Parallel()
	f := onConflictFixture(t)
	ctx := context.Background()
	if p := dev31(t, f); !readyBarOrder(p) {
		t.Fatalf("DEV-31 behind main by 1 = %+v, want ready but for DEV-28: it merges cleanly", p)
	}
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{}); err != nil {
		t.Fatalf("Merge of a behind, clean, approved pull request: %v", err)
	}
	if !slices.Equal(f.prs.merges, []int{8}) {
		t.Errorf("merges = %v, want #8", f.prs.merges)
	}
	evs, err := f.st.ListKindEvents(ctx, f.run.ID, EventMergedBehind)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Subject != "DEV-28" || !strings.Contains(evs[0].Body, "behind main by 1 commit with no conflict") {
		t.Errorf("merged-behind events = %+v, want one for DEV-28 saying it merged behind main by 1 commit with no conflict", evs)
	}
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); len(got) != 0 {
		t.Errorf("branch updates = %q, want none: neither conflicts", got)
	}
	if p := dev31(t, f); !p.Ready {
		t.Errorf("DEV-31 after #8 merged = %+v, want still ready", p)
	}
}

// With on_conflict, a person asking to merge a behind, clean pull request
// that still waits on something else (here its CI) is refused for that
// wait alone, and its branch is not updated.
func TestOnConflictAMergeRefusedForAnotherWaitDoesNotUpdate(t *testing.T) {
	t.Parallel()
	f := onConflictFixture(t)
	f.prs.set(func(p *fakePRs) { p.checks = map[string]github.Checks{"h8": {Total: 2, Pending: 1}} })
	_, err := f.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true})
	if err == nil || !strings.Contains(err.Error(), "CI running") || strings.Contains(err.Error(), "asked GitHub") {
		t.Fatalf("merge = %v, want a refusal for its running CI alone", err)
	}
	if got := f.prs.updatesOf(); len(got) != 0 {
		t.Errorf("branch updates = %q, want none: it merges cleanly", got)
	}
}

// With on_conflict, a pull request that conflicts with its base is not
// ready and is left to the run's base merge, which sends it to its
// builder: GitHub cannot resolve conflicts.
func TestOnConflictABehindConflictingPullRequestIsNotMerged(t *testing.T) {
	t.Parallel()
	f := onConflictFixture(t)
	f.prs.set(func(p *fakePRs) {
		pr := p.pulls[8]
		pr.MergeState = "dirty"
		p.pulls[8] = pr
	})
	ctx := context.Background()
	_, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{})
	if err == nil {
		t.Fatal("Merge of a conflicting pull request succeeded")
	}
	if len(f.prs.merges) != 0 || len(f.prs.updatesOf()) != 0 {
		t.Errorf("merges %v, updates %q; want neither: the run's base merge resolves it", f.prs.merges, f.prs.updatesOf())
	}
}

// With on_conflict, a base whose rules require an up-to-date head (strict
// checks in its ruleset, or GitHub saying the pull request is behind) is
// still brought up to date, as always.
func TestOnConflictAStrictBaseStillUpdates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(p *fakePRs)
	}{
		{"ruleset strict", func(p *fakePRs) { p.strict = map[string]bool{"main": true} }},
		{"GitHub says behind", func(p *fakePRs) {
			pr := p.pulls[8]
			pr.MergeState = "behind"
			p.pulls[8] = pr
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := onConflictFixture(t)
			f.prs.set(tt.set)
			_, err := f.b.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{})
			if err == nil || !strings.Contains(err.Error(), "asked GitHub to merge main into it") {
				t.Fatalf("Merge = %v, want a refusal saying afm updated the branch", err)
			}
			if len(f.prs.merges) != 0 || !slices.Equal(f.prs.updatesOf(), []string{"#8 at h8"}) {
				t.Errorf("merges %v, updates %q; want no merge and #8 updated", f.prs.merges, f.prs.updatesOf())
			}
		})
	}
}

// With on_conflict, a ruleset afm cannot read keeps today's behaviour, and
// afm says why.
func TestOnConflictAnUnreadableRulesetUpdatesAsAlways(t *testing.T) {
	t.Parallel()
	f := onConflictFixture(t)
	var logged lockedLog
	f.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	f.prs.set(func(p *fakePRs) { p.strictErr = errors.New("HTTP 403: Resource not accessible") })
	ctx := context.Background()
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#8 at h8", "#10 at h10"}) {
		t.Errorf("branch updates = %q, want #8 and #10 updated as always", got)
	}
	if s := logged.String(); !strings.Contains(s, "update_branch") || !strings.Contains(s, "HTTP 403") {
		t.Errorf("log = %s, want afm saying it could not read the rules and updates as always", s)
	}
}

// With on_conflict and in_order, the next in line is put to people as soon
// as it is green, however far behind its base it is.
func TestOnConflictInOrderTheNextIsAskedWhileBehind(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	h.b.cfg.Pack.Review.UpdateBranch = pack.UpdateOnConflict
	ctx := context.Background()
	h.poll(t)
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[8] = "APPROVED"
		pr := p.pulls[8]
		pr.MergeState = "clean"
		p.pulls[8] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	h.prs.set(func(p *fakePRs) { p.approval = github.Approval{} })
	sent := h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Equal(got, []int{8, 10}) {
		t.Fatalf("#10 green and behind main: marked ready %v, want #10 next at once", got)
	}
	if len(sent) != 2 || !strings.Contains(sent[1], "DEV-31") {
		t.Errorf("posted %q, want DEV-31 asked second", sent)
	}
	if got := h.prs.updatesOf(); len(got) != 0 {
		t.Errorf("branch updates %q, want none", got)
	}
}
