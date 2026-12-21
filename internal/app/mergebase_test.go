package app

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// baseFixture is mergeFixture with both pull requests into main and green
// on its tip t1, before either merged.
func baseFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := mergeFixture(t)
	f.prs.set(func(p *fakePRs) {
		for _, n := range []int{8, 10} {
			pr := p.pulls[n]
			pr.BaseRef = "main"
			p.pulls[n] = pr
		}
		p.tips = map[string]string{"main": "t1"}
		p.contains = map[string][]string{"h8": {"t1"}, "h10": {"t1"}}
	})
	return f
}

// dev31 is DEV-31's pull request as Ready to merge shows it.
func dev31(t *testing.T, f *backendFixture) api.MergePR {
	t.Helper()
	const key = "DEV-31"
	got, err := f.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got.PRs, func(p api.MergePR) bool { return p.Ticket == key })
	if i < 0 {
		t.Fatalf("Ready to merge = %+v, has no %s", got, key)
	}
	return got.PRs[i]
}

// readyBarOrder reports whether p is ready but for waiting on DEV-28,
// whose api it consumes, to merge first: afm merge refuses it until then,
// so Ready to merge no longer calls it ready.
func readyBarOrder(p api.MergePR) bool {
	return p.Ready || p.AheadOfOrder && len(p.Waits) == 1 && strings.HasPrefix(p.Waits[0], "waits for DEV-28 to merge first")
}

// Two pull requests each green on the old base, the second failing once the
// first is merged: afm merges the first, then holds the second until it is
// green on the new base.
func TestMergeAllHoldsTheNextUntilItsCIPassedOnTheNewBase(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	if p := dev31(t, f); !readyBarOrder(p) {
		t.Fatalf("DEV-31 before any merge = %+v, want ready but for DEV-28: green on main's tip", p)
	}

	res, err := f.b.MergeEpicReady(ctx, fixtureEpic, api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-28", "DEV-31"}, By: "naresh"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.prs.merges, []int{8}) || res.Failed != "DEV-31" || !strings.Contains(res.Reason, "CI on the new base") {
		t.Fatalf("merge all = %+v, merges %v; want #8 merged and DEV-31 held for CI on the new base", res, f.prs.merges)
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#10 at h10"}) {
		t.Errorf("branch updates = %q, want afm to ask GitHub to merge main into #10 at the head it checked", got)
	}
	p := dev31(t, f)
	if p.Ready || !slices.Contains(p.Waits, "CI on the new base: its CI ran before main moved on by 1 commit") ||
		p.Doing != "updating its branch to main's newest commits: afm asked GitHub to merge main into it since DEV-28 #8 merged as mh8; CI runs again on the new head" {
		t.Errorf("DEV-31 after #8 merged = %+v, want it waiting for CI on the new base, saying why", p)
	}

	// GitHub merges main in; CI on the new head fails, as #1791's did.
	f.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.HeadSHA = "h10b"
		p.pulls[10] = pr
		p.contains["h10b"] = []string{"mh8"}
		p.checks = map[string]github.Checks{"h10b": {Total: 2, Failing: []string{"test"}}}
	})
	p = dev31(t, f)
	if p.Ready || !slices.Contains(p.Waits, "CI failed: test on the new base: main since DEV-28 #8 merged as mh8") {
		t.Errorf("DEV-31 red on the new base = %+v, want it held, saying its CI failed on the new base", p)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err == nil {
		t.Fatal("DEV-31 merged while red on the new base")
	}

	// Fixed and green on the new base: it merges.
	f.prs.set(func(p *fakePRs) { p.checks = nil })
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatalf("DEV-31 green on the new base: %v", err)
	}
	if !slices.Equal(f.prs.merges, []int{8, 10}) {
		t.Errorf("merges = %v, want 8 then 10", f.prs.merges)
	}
}

// A single merge refuses a pull request green only on an older base, and
// asks GitHub to merge the base into it.
func TestMergeOfAPullRequestBehindItsBaseUpdatesItInstead(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	_, err := f.b.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{})
	if err == nil || !strings.Contains(err.Error(), "CI on the new base") || !strings.Contains(err.Error(), "asked GitHub to merge main into it") {
		t.Fatalf("Merge = %v, want a refusal saying afm updated the branch", err)
	}
	if len(f.prs.merges) != 0 || !slices.Equal(f.prs.updatesOf(), []string{"#8 at h8"}) {
		t.Errorf("merges %v, updates %q; want no merge and #8 updated", f.prs.merges, f.prs.updatesOf())
	}
}

// A person merges on GitHub, so main moves with no afm merge: afm's sweep
// still asks GitHub to bring each open pull request up to date, once per
// base commit, says so, and the pull request is ready once its CI passes
// on the new head.
func TestABaseMovedOutsideAfmUpdatesThePullRequestThenItIsReady(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	for range 2 {
		if err := f.b.watchPRs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#8 at h8", "#10 at h10"}) {
		t.Fatalf("branch updates = %q, want #8 and #10 each updated once", got)
	}
	const updating = "updating its branch to main's newest commits"
	p := dev31(t, f)
	if p.Ready || !strings.HasPrefix(p.Doing, updating) || !strings.Contains(p.Doing, "since main moved on to t2") {
		t.Errorf("DEV-31 behind main = %+v, want afm updating its branch", p)
	}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Ticket == "DEV-31" })
	if i < 0 || !strings.Contains(items[i].Text, "afm is "+updating) {
		t.Errorf("inbox = %+v, want DEV-31 saying afm is %s", items, updating)
	}
	if _, err := f.b.MergeCheck(ctx, api.Latest, "DEV-31", ""); err != nil {
		t.Fatal(err)
	}

	// GitHub merges main in; CI runs on the new head, then passes.
	f.prs.set(func(p *fakePRs) {
		pr := p.pulls[10]
		pr.HeadSHA = "h10b"
		p.pulls[10] = pr
		p.contains["h10b"] = []string{"t2"}
		p.checks = map[string]github.Checks{"h10b": {Total: 2, Pending: 1}}
	})
	if p = dev31(t, f); p.Ready || !slices.Contains(p.Waits, "CI running (1 of 2 checks) on the new base: main since main moved on to t2") {
		t.Errorf("DEV-31 with CI running on the new head = %+v, want it waiting for that CI", p)
	}
	f.prs.set(func(p *fakePRs) { p.checks = nil })
	if p = dev31(t, f); !readyBarOrder(p) {
		t.Errorf("DEV-31 green on the new base = %+v, want ready but for DEV-28", p)
	}
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); len(got) != 2 {
		t.Errorf("branch updates = %q, want no more once it holds main's tip", got)
	}
}

// A pull request in conflict is left to the run's base merge, and none is
// asked into a red base: merging it in only spreads the failure.
func TestTheSweepLeavesConflictsAndRedBases(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) {
		p.tips["main"] = "t2"
		pr := p.pulls[8]
		pr.MergeState = "dirty"
		p.pulls[8] = pr
		p.checks = map[string]github.Checks{"t2": {Total: 1, Failing: []string{"test"}}}
	})
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); len(got) != 0 {
		t.Fatalf("branch updates into a red base = %q, want none", got)
	}
	f.prs.set(func(p *fakePRs) { p.checks = nil })
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#10 at h10"}) {
		t.Errorf("branch updates once main is green = %q, want only #10: #8 conflicts", got)
	}
}

// afm watches a base it merged into even once no pull request into it is
// open, and whichever run the inbox reads: a red main after afm merged the
// repo's last pull request still shows in the inbox and on the epic page.
func TestARedBaseIsToldWithNoPullRequestLeftAndAnotherRunLatest(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.contains["h10"] = []string{"t1", "mh8"} })
	for _, k := range []string{"DEV-28", "DEV-31"} {
		if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, k, api.EpicMergeRequest{Confirm: true}); err != nil {
			t.Fatalf("merge %s: %v", k, err)
		}
		f.ticketDone(t, k) // the run sees it merged
	}
	if _, err := f.st.CreateRun(ctx, store.Run{Epic: "Other", StartedBy: "n", State: "running", Repo: "o/other"}); err != nil {
		t.Fatal(err)
	}
	f.prs.set(func(p *fakePRs) {
		p.checks = map[string]github.Checks{"mh10": {Total: 3, Failing: []string{"integration"}}}
	})
	notice := "main is red: CI failed on mh10 (integration) after afm merged DEV-31 #10 as mh10; until it is green, afm merges into main only a pull request whose CI passed on its red tip"

	if got := f.baseNotices(t); !slices.Equal(got, []string{"o/r: " + notice}) {
		t.Errorf("inbox red base notices = %q, want the one for o/r", got)
	}
	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil || len(got.PRs) != 0 || !slices.Equal(got.Stopped, []string{"o/r: " + notice}) {
		t.Errorf("Ready to merge = %+v, %v; want no pull requests and the stop notice", got, err)
	}

	f.prs.set(func(p *fakePRs) { p.checks = nil })
	if got := f.baseNotices(t); len(got) != 0 {
		t.Errorf("inbox once main is green = %q, want no red base notice", got)
	}
	if got, err = f.b.EpicMerges(ctx, fixtureEpic); err != nil || len(got.Stopped) != 0 {
		t.Errorf("Ready to merge once main is green = %+v, %v; want no stop notice", got, err)
	}
}

// ticketDone records the run's ticket as done.
func (f *backendFixture) ticketDone(t *testing.T, key string) {
	t.Helper()
	ctx := context.Background()
	got, err := f.st.GetTicket(ctx, f.run.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	got.State = "done"
	if err := f.st.SaveTicket(ctx, got); err != nil {
		t.Fatal(err)
	}
}

// baseNotices are the latest inbox's red base notices, as "<repo>: <text>".
func (f *backendFixture) baseNotices(t *testing.T) []string {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range items {
		if it.Kind == api.InboxBaseRed {
			out = append(out, it.Subject+": "+it.Text)
		}
	}
	return out
}

// A red main after an afm merge stops further merges into that repo, says
// so in the inbox and on the epic page naming the merge, and lifts once
// main is green again.
func TestARedBaseAfterAnAfmMergeStopsMergesUntilItIsGreen(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	// Main's CI fails on the merge; #10 is green, but only on the base
	// before it (only one green on the red tip is let through).
	f.prs.set(func(p *fakePRs) {
		p.checks = map[string]github.Checks{"mh8": {Total: 3, Failing: []string{"integration"}}}
	})
	notice := "main is red: CI failed on mh8 (integration) after afm merged DEV-28 #8 as mh8; until it is green, afm merges into main only a pull request whose CI passed on its red tip"

	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready != 0 || !slices.Equal(got.Stopped, []string{"o/r: " + notice}) {
		t.Errorf("Ready to merge = %+v, want nothing ready and the stop notice", got)
	}
	if p := dev31(t, f); !slices.Contains(p.Waits, notice) {
		t.Errorf("DEV-31 = %+v, want it waiting on the red base", p)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err == nil || !strings.Contains(err.Error(), "main is red") {
		t.Fatalf("merging into a red main = %v, want a refusal", err)
	}
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{}); err == nil || !strings.Contains(err.Error(), "main is red") {
		t.Fatalf("afm merge into a red main = %v, want a refusal", err)
	}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == api.InboxBaseRed })
	if i < 0 || items[i].Subject != "o/r" || items[i].Text != notice {
		t.Errorf("inbox = %+v, want the red base notice for o/r", items)
	}

	mergesOnceMainIsGreen(t, f)
}

// mergesOnceMainIsGreen is main green again: merging resumes and the red
// base notice goes. #10 is brought up to date first, then merges once
// green on the new base.
func mergesOnceMainIsGreen(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.checks = nil })
	if items, err := f.b.Inbox(ctx, api.Latest); err != nil || slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Kind == api.InboxBaseRed }) {
		t.Errorf("inbox once main is green = %+v, %v; want no red base notice", items, err)
	}
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); !slices.Contains(got, "#10 at h10") {
		t.Fatalf("branch updates once main is green = %q, want #10 updated", got)
	}
	f.prs.set(func(p *fakePRs) { gitHubMergesBaseIn(p, 10, "h10b", "mh8") })
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatalf("DEV-31 once main is green: %v", err)
	}
}

// A pull request behind its base that afm has not asked GitHub to update
// is not said to be updating: it would show "afm is doing: updating its
// branch" while nothing tracked the ticket. Once the sweep asks, it is.
func TestABranchAfmHasNotStartedUpdatingIsNotSaidToBeUpdating(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	p := dev31(t, f)
	if strings.HasPrefix(p.Doing, "updating its branch") || !strings.HasPrefix(p.Doing, "nothing yet: afm has not started") {
		t.Fatalf("DEV-31 behind main, no update asked: doing %q, want it saying afm has not started an update", p.Doing)
	}
	if err := f.b.watchPRs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p := dev31(t, f); !strings.HasPrefix(p.Doing, "updating its branch") {
		t.Fatalf("DEV-31 once the sweep asked: doing %q, want it updating its branch", p.Doing)
	}
}

// GitHub accepts afm's request to merge the base into a pull request but
// never does it, so the pull request would sit "updating its branch"
// with nothing logged. Once updateWait passes the request has lapsed:
// Ready to merge says so rather than "updating its branch", and the
// sweep logs it as failed with the reason, then asks again.
func TestABranchUpdateGitHubNeverMakesIsLoggedAsFailedAndAskedAgain(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	var logged lockedBuffer
	f.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); len(got) != 2 {
		t.Fatalf("branch updates = %q, want #8 and #10 each asked once", got)
	}

	// Logged the moment it lapses, by the update check, not at the next
	// sweep up to sweepInterval later; once, however often it is read.
	if updateWait+updateCheck > 5*time.Minute {
		t.Errorf("a lapse is logged up to %s after afm asked, want within 5 minutes", updateWait+updateCheck)
	}
	later := time.Now().Add(updateWait + time.Second)
	f.b.cfg.Now = func() time.Time { return later }
	stop := f.b.startUpdateChecks(ctx, 10*time.Millisecond)
	eventually(func() bool { return strings.Count(logged.String(), "branch update failed") == 2 })
	stop()
	p := dev31(t, f)
	if strings.HasPrefix(p.Doing, "updating its branch") || !strings.Contains(p.Doing, "GitHub has not merged main into it") {
		t.Errorf("DEV-31 after GitHub ignored the update for %s = %q, want it saying the update lapsed", updateWait, p.Doing)
	}
	out := logged.String()
	if strings.Count(out, "branch update failed") != 2 || !strings.Contains(out, "ticket=DEV-31") ||
		!strings.Contains(out, "head is still h10") {
		t.Errorf("log = %s\nwant the lapsed update logged as failed once each for DEV-28 and DEV-31, with the reason", out)
	}
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.prs.updatesOf(); !slices.Equal(got, []string{"#8 at h8", "#10 at h10", "#8 at h8", "#10 at h10"}) {
		t.Errorf("branch updates = %q, want each asked again once the first lapsed", got)
	}
}

// Read before the update check gets to it, as afm merge may, a lapsed
// update is logged as failed then, so nothing says afm logged it before
// it has.
func TestALapsedBranchUpdateIsLoggedWhenRead(t *testing.T) {
	t.Parallel()
	f := baseFixture(t)
	ctx := context.Background()
	var logged lockedBuffer
	f.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	f.prs.set(func(p *fakePRs) { p.tips["main"] = "t2" })
	if err := f.b.watchPRs(ctx); err != nil {
		t.Fatal(err)
	}
	if dev31(t, f); strings.Contains(logged.String(), "branch update failed") {
		t.Fatalf("log = %s\nwant nothing failed before updateWait", logged.String())
	}
	later := time.Now().Add(updateWait + time.Second)
	f.b.cfg.Now = func() time.Time { return later }
	dev31(t, f)
	dev31(t, f)
	if out := logged.String(); strings.Count(out, "branch update failed") != 2 {
		t.Errorf("log = %s\nwant the lapse logged once each for DEV-28 and DEV-31 as it was read", out)
	}
}
