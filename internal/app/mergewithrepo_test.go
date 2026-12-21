package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// withRepoFixture is f with o/data as a with-repo of its run, DEV-50 built
// there with pull request 46, and GitHub answering for each repo on its
// own: o/r has no pull request 46.
func withRepoFixture(t *testing.T) (*backendFixture, *fakePRs) {
	t.Helper()
	ctx := context.Background()
	f := newBackendFixture(t)
	if err := f.st.SetRunRepos(ctx, f.run.ID, []store.RunRepo{{Repo: "o/r"}, {Repo: "o/data"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-50", Repo: "o/data", State: "review", Branch: "afm/dev-50", PR: 46}); err != nil {
		t.Fatal(err)
	}
	f.prs.pullErr = fmt.Errorf("gh api repos/o/r/pulls/46: %w", github.ErrNotFound)
	data := newFakePRs()
	f.b.cfg.PRs = func(repo string) (pullRequests, error) {
		if strings.EqualFold(repo, "o/data") {
			return data, nil
		}
		return f.prs, nil
	}
	return f, data
}

// A ticket a run built in one of its with-repos merges
// in that repo, through the same checks, and the merge is recorded.
func TestBackendMergeTicketInAWithRepo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ref  api.RunRef
		repo string
	}{
		{"latest", api.Latest, ""},
		{"run", 0, ""},
		{"latest in the with-repo", api.Latest, "o/data"},
		{"run in the with-repo", 0, "o/data"},
		{"run in its own repo", 0, "o/r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mergesInWithRepo(t, tc.ref, tc.repo)
		})
	}
}

// mergesInWithRepo merges DEV-50 in run ref (the fixture's run when zero),
// naming repo, and checks it merged in o/data and was recorded.
func mergesInWithRepo(t *testing.T, ref api.RunRef, repo string) {
	t.Helper()
	ctx := context.Background()
	f, data := withRepoFixture(t)
	if ref == 0 {
		ref = api.RunRef(f.run.ID)
	}
	res, err := f.b.Merge(ctx, ref, "DEV-50", api.MergeOptions{GitHubRepo: repo, Method: "squash", By: "naresh"})
	want := api.MergeResult{Ticket: "DEV-50", RunID: f.run.ID, PR: 46, Commit: "msha46", URL: "u46"}
	if err != nil || !reflect.DeepEqual(res, want) {
		t.Fatalf("Merge = %+v, %v; want %+v", res, err, want)
	}
	if !slices.Equal(data.merges, []int{46}) || len(f.prs.merges) != 0 {
		t.Fatalf("merged %v in o/data and %v in o/r; want #46 in o/data only", data.merges, f.prs.merges)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-50", EventOperatorMerged)
	if err != nil || len(evs) != 1 || mergedAs(evs) != "msha46" {
		t.Fatalf("merged events = %+v, %v; want the merge recorded as msha46", evs, err)
	}
}

// The with-repo's pull request goes through the checks afm merge always
// runs: one not approved is refused and nothing merges.
func TestBackendMergeInAWithRepoChecksFirst(t *testing.T) {
	t.Parallel()
	f, data := withRepoFixture(t)
	data.approval = github.Approval{}
	data.setDecision(46, "REVIEW_REQUIRED")
	_, err := f.b.Merge(context.Background(), api.Latest, "DEV-50", api.MergeOptions{Method: "squash"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "not approved") {
		t.Fatalf("unapproved: %v, want a conflict saying why", err)
	}
	if len(data.merges) != 0 || len(f.prs.merges) != 0 {
		t.Fatalf("merged %v / %v after a refusal", data.merges, f.prs.merges)
	}
}

// A repo the run does not build in is still refused, naming the run's
// repos.
func TestBackendMergeRefusesARepoNotTheRuns(t *testing.T) {
	t.Parallel()
	f, data := withRepoFixture(t)
	_, err := f.b.Merge(context.Background(), api.RunRef(f.run.ID), "DEV-50", api.MergeOptions{GitHubRepo: "o/elsewhere", Method: "squash"})
	if !errors.Is(err, api.ErrInvalid) || !strings.Contains(err.Error(), "o/data") {
		t.Fatalf("Merge = %v, want ErrInvalid naming the run's repos", err)
	}
	if len(data.merges) != 0 {
		t.Fatalf("merged %v after a refusal", data.merges)
	}
}
