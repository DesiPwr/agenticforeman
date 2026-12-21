package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
)

// gitHubMergesBaseIn is GitHub merging base commit tip into pull request
// n: its head becomes head, which holds tip.
func gitHubMergesBaseIn(p *fakePRs, n int, head, tip string) {
	pr := p.pulls[n]
	pr.HeadSHA = head
	p.pulls[n] = pr
	p.contains[head] = []string{tip}
}

// redTip makes main's tip t2, red, held by the heads given; every other
// head holds only t1, so is green on an older base.
func redTip(p *fakePRs, heads ...string) {
	p.tips["main"] = "t2"
	for _, h := range heads {
		p.contains[h] = []string{"t2"}
	}
	p.checks = map[string]github.Checks{"t2": {Total: 3, Failing: []string{"integration"}}}
}

func isRedWait(w string) bool { return strings.HasPrefix(w, "main is red") }

// While main is red, a pull request green on its red tip fixes it: afm
// says so and merges it, while one green only on an older base is held;
// once main is green, that one is brought up to date and merges.
func TestAPullRequestGreenOnTheRedTipMergesWhileMainIsRed(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { redTip(p, "h8") })
	onlyTheFixIsOffered(t, f)

	// Merge all merges the fix; main's tip is then its merge, green, and
	// DEV-31 is held for CI on it.
	res, err := f.b.MergeEpicReady(ctx, fixtureEpic, api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-28", "DEV-31"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.prs.merges, []int{8}) || res.Failed != "DEV-31" || !strings.Contains(res.Reason, "CI on the new base") {
		t.Fatalf("merge all = %+v, merges %v; want #8 merged and DEV-31 held for CI on the new base", res, f.prs.merges)
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#10 at h10"}) {
		t.Errorf("branch updates = %q, want #10 brought up to date with the fixed main", got)
	}

	f.prs.set(func(p *fakePRs) { gitHubMergesBaseIn(p, 10, "h10b", "mh8") })
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatalf("DEV-31 green on the fixed main: %v", err)
	}
	if !slices.Equal(f.prs.merges, []int{8, 10}) {
		t.Errorf("merges = %v, want the fix, then DEV-31", f.prs.merges)
	}
}

// onlyTheFixIsOffered checks that with main red, DEV-28 (green on its red
// tip) is offered as fixing red main and DEV-31 is held and refused, with
// nothing merged or updated.
func onlyTheFixIsOffered(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PRs) != 2 || len(got.Stopped) != 1 || got.Ready != 1 {
		t.Fatalf("Ready to merge = %+v, want two pull requests, one ready, and main stopped", got)
	}
	fix, held := got.PRs[0], got.PRs[1]
	if fix.Ticket != "DEV-28" || !fix.Ready || !fix.FixesRed {
		t.Errorf("DEV-28 = %+v, want ready, fixing red main", fix)
	}
	if held.Ticket != "DEV-31" || held.Ready || held.FixesRed || !slices.ContainsFunc(held.Waits, isRedWait) {
		t.Errorf("DEV-31 = %+v, want held by the red base", held)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err == nil || !strings.Contains(err.Error(), "main is red") {
		t.Fatalf("DEV-31 into a red main = %v, want a refusal", err)
	}
	if len(f.prs.merges) != 0 || len(f.prs.updatesOf()) != 0 {
		t.Errorf("merges %v, updates %q; want none into a red base", f.prs.merges, f.prs.updatesOf())
	}
}

// An approved pull request green only on an older base, held by nothing
// but red main, waits on that base: it shows as merging on its own, saying
// main is red, rather than leaving the feed with no word of why.
func TestAnApprovedPullRequestHeldByARedBaseShowsAsWaitingOnIt(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { redTip(p) })
	got, err := f.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got.Merging, func(m api.FeedMerge) bool { return m.Ticket == "DEV-28" })
	if i < 0 {
		t.Fatalf("merging = %+v, want DEV-28 waiting on red main", got.Merging)
	}
	if m := got.Merging[i]; m.Waits != "ci" || !isRedWait(m.Why) {
		t.Errorf("DEV-28 merging = %+v, want it waiting on CI because main is red", m)
	}
	if slices.ContainsFunc(got.Items, func(it api.FeedItem) bool { return it.Ticket == "DEV-28" && it.Kind == "merge" }) {
		t.Errorf("items = %+v, want no Merge item into a red main", got.Items)
	}
}

// A pull request that fixes red main is listed, and merged, before the
// others, whatever its place in build order.
func TestAPullRequestThatFixesRedMainGoesFirst(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { redTip(p, "h10") })

	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range got.PRs {
		order = append(order, p.Ticket)
	}
	if !slices.Equal(order, []string{"DEV-31", "DEV-28"}) || !got.PRs[0].FixesRed || got.PRs[0].Order != 1 || got.PRs[1].Order != 2 {
		t.Errorf("Ready to merge = %+v, want DEV-31, fixing red main, first", got.PRs)
	}

	open, err := f.b.epicPRs(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	order = order[:0]
	for _, o := range f.b.fixesRedFirst(ctx, open) {
		order = append(order, o.ticket.Key)
	}
	if !slices.Equal(order, []string{"DEV-31", "DEV-28"}) {
		t.Errorf("merge all's order = %q, want the fix first", order)
	}
}
