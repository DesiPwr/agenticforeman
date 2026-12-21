package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// epicFixture is the backend fixture's run as epic ORBIT's: DEV-28 (PR 8)
// produces what DEV-31 (PR 10) consumes, both open, clean, approved and
// green unless a test says otherwise.
func mergeFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := newBackendFixture(t)
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "h8", URL: "u8", Title: "Invoices API (DEV-28)", MergeState: "clean"}
	f.prs.pulls[10] = github.Pull{Number: 10, State: github.Open, HeadSHA: "h10", URL: "u10", Title: "Invoice page (DEV-31)", MergeState: "clean"}
	return f
}

const fixtureEpic = "AgenticForeman 0.1"

// A repo whose rules require no review gives no review decision: its green
// pull request with no approval is ready and merges, as afm's own private
// repo's #222 should have.
func TestAPullRequestWithNoApprovalIsReadyWhereNoReviewIsRequired(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	f.prs.set(func(p *fakePRs) { p.approval = github.Approval{} })
	got, err := f.b.MergeCheck(ctx, api.Latest, "DEV-28", "")
	if err != nil || !got.Ready {
		t.Fatalf("MergeCheck = %+v, %v; want ready with no approval", got, err)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatalf("merge with no approval where none is required: %v", err)
	}
}

func (f *backendFixture) event(t *testing.T, kind, key, body string) {
	t.Helper()
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: kind, Subject: key, Body: body}); err != nil {
		t.Fatal(err)
	}
}

func TestEpicMergesOffersOnlyMergeableGreenPullRequests(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	f.prs.checks = map[string]github.Checks{"h10": {Total: 2, Failing: []string{"test"}}}
	f.prs.pulls[10] = github.Pull{Number: 10, State: github.Open, HeadSHA: "h10", URL: "u10", Title: "Invoice page (DEV-31)", MergeState: "unstable"}
	f.event(t, scheduler.EventCIFixRound, "DEV-31", `{}`)
	f.event(t, review.EventQAFindings, "DEV-28", `{"round":0,"findings":[]}`)
	f.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":0,"findings":[{"severity":"should-fix","file":"api.go","line":3,"summary":"name the error"}]}`)

	got, err := f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PRs) != 2 || got.Ready != 1 {
		t.Fatalf("EpicMerges = %+v, want two open pull requests, one ready", got)
	}
	ready, red := got.PRs[0], got.PRs[1]
	if ready.Ticket != "DEV-28" || !ready.Ready || ready.Repo != "o/r" || ready.PR != 8 || ready.URL != "u8" || ready.Order != 1 ||
		ready.CI != "passed" || ready.QA != "passed" || ready.Review != "passed" || !ready.Mergeable ||
		!slices.Equal(ready.ShouldFix, []string{"api.go:3: name the error"}) {
		t.Errorf("DEV-28 = %+v, want ready, first in build order, with the review's should-fix finding", ready)
	}
	if red.Ticket != "DEV-31" || red.Ready || red.CI != "failed" || !slices.Equal(red.Waits, []string{"CI failed: test"}) ||
		red.Doing != "fix round 1: the builder fixes the failing checks" || red.Order != 2 {
		t.Errorf("DEV-31 = %+v, want not ready, waiting on CI, with afm's fix round", red)
	}

	// A must-fix finding takes the Merge button away.
	f.event(t, review.EventReviewFindings, "DEV-28",
		`{"round":1,"findings":[{"severity":"must-fix","file":"api.go","line":9,"summary":"no test"}]}`)
	got, err = f.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got.Ready != 0 || got.PRs[0].Review != "1 must-fix" || !slices.Equal(got.PRs[0].Waits, []string{"1 must-fix finding"}) {
		t.Errorf("after a must-fix: %+v", got.PRs[0])
	}
}

func TestMergeEpicPRMergesOnlyAReadyOneAsThePerson(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	f.prs.checks = map[string]github.Checks{"h10": {Total: 2, Pending: 1}}
	_, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "naresh"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "CI running") {
		t.Fatalf("merging a pull request still in CI = %v, want a conflict saying why", err)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-29", api.EpicMergeRequest{Confirm: true}); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("merging a ticket with no open pull request = %v, want not found", err)
	}
	if _, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{By: "naresh"}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("merging without the confirm = %v, want invalid", err)
	}
	if len(f.prs.merges) != 0 {
		t.Fatalf("merged %v before a confirmed ready merge", f.prs.merges)
	}

	res, err := f.b.MergeEpicPR(ctx, fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true, By: "naresh"})
	if err != nil || res.PR != 8 || res.Commit != "mh8" {
		t.Fatalf("MergeEpicPR = %+v, %v", res, err)
	}
	if !slices.Equal(f.prs.subjects, []string{"#8 Invoices API (DEV-28) (#8)"}) {
		t.Errorf("merge subjects = %q, want the conventions' squash subject", f.prs.subjects)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-28", EventOperatorMerged)
	if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Body, "by naresh") {
		t.Fatalf("merge events = %+v, %v; want one saying who merged", evs, err)
	}
}

// The squash merge's commit takes its scope and type from the pull
// request's commits and changed files, as its title did.
func TestMergeEpicPRSquashesWithTheScopeOfTheChange(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	f.b.cfg.Pack.Git = naming.Shapes{Commit: "{type}({scope}): {summary} ({KEY})"}
	f.prs.set(func(p *fakePRs) {
		p.commits = map[int][]string{8: {"test(orbit): pin the clock", "test(utils): seed it"}}
		p.files = map[int][]string{8: {"orbit/clock_test.go", "utils/rand_test.go"}}
	})
	if _, err := f.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"#8 test(orbit): Invoices API (DEV-28)"}; !slices.Equal(f.prs.subjects, want) {
		t.Errorf("merge subjects = %q, want %q", f.prs.subjects, want)
	}
}

func TestMergeEpicPRUsesTheReposOwnMethod(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	f.prs.methods = &github.MergeMethods{Merge: true, Rebase: true}
	if _, err := f.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.prs.merges, []int{8}) || len(f.prs.subjects) != 0 {
		t.Errorf("merges %v, subjects %q; want PR 8 by merge commit, GitHub's own title", f.prs.merges, f.prs.subjects)
	}

	f = mergeFixture(t)
	f.prs.methods = &github.MergeMethods{Rebase: true}
	_, err := f.b.MergeEpicPR(context.Background(), fixtureEpic, "DEV-28", api.EpicMergeRequest{Confirm: true})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "rebase") || len(f.prs.merges) != 0 {
		t.Errorf("a rebase-only repo: err %v, merges %v; want a refusal", err, f.prs.merges)
	}
}

func TestMergeEpicReadyMergesInBuildOrder(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	res, err := f.b.MergeEpicReady(context.Background(), fixtureEpic,
		api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-31", "DEV-28"}, By: "naresh"})
	if err != nil || res.Failed != "" || len(res.Merged) != 2 {
		t.Fatalf("MergeEpicReady = %+v, %v", res, err)
	}
	if !slices.Equal(f.prs.merges, []int{8, 10}) {
		t.Errorf("merges %v, want the producer's 8 before its consumer's 10", f.prs.merges)
	}
}

func TestMergeEpicReadyStopsAtTheFirstFailure(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	f.prs.refuse = map[int]bool{8: true}
	res, err := f.b.MergeEpicReady(context.Background(), fixtureEpic,
		api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-28", "DEV-31"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != "DEV-28" || !strings.Contains(res.Reason, "not mergeable") || len(res.Merged) != 0 ||
		!slices.Equal(res.Left, []string{"DEV-31"}) {
		t.Errorf("MergeEpicReady = %+v, want it stopped at DEV-28 with GitHub's reason, DEV-31 left", res)
	}
	if len(f.prs.merges) != 0 {
		t.Errorf("merged %v after the first failure", f.prs.merges)
	}
}

func TestMergeEpicReadyMergesOnlyWhatWasConfirmed(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	ctx := context.Background()
	if _, err := f.b.MergeEpicReady(ctx, fixtureEpic, api.EpicMergeAllRequest{Tickets: []string{"DEV-28"}}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("merge all without the confirm = %v, want invalid", err)
	}
	res, err := f.b.MergeEpicReady(ctx, fixtureEpic, api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-28"}})
	if err != nil || len(res.Merged) != 1 || !slices.Equal(f.prs.merges, []int{8}) {
		t.Fatalf("MergeEpicReady = %+v, %v; merges %v; want only the confirmed DEV-28", res, err, f.prs.merges)
	}
	// A confirmed pull request that stopped being ready is not merged.
	f = mergeFixture(t)
	f.prs.pulls[8] = github.Pull{Number: 8, State: github.Open, HeadSHA: "h8", URL: "u8", MergeState: "dirty"}
	res, err = f.b.MergeEpicReady(ctx, fixtureEpic, api.EpicMergeAllRequest{Confirm: true, Tickets: []string{"DEV-28", "DEV-31"}})
	if err != nil || res.Failed != "DEV-28" || !strings.Contains(res.Reason, "conflicts with its base") || len(f.prs.merges) != 0 {
		t.Fatalf("MergeEpicReady = %+v, %v; merges %v; want it stopped at the conflicting DEV-28", res, err, f.prs.merges)
	}
}

func TestMergeCheckOfATicket(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	pr, err := f.b.MergeCheck(context.Background(), api.Latest, "DEV-28", "")
	if err != nil || !pr.Ready || pr.Title != "Invoices API (DEV-28)" || pr.Repo != "o/r" || pr.PR != 8 {
		t.Fatalf("MergeCheck = %+v, %v", pr, err)
	}
}
