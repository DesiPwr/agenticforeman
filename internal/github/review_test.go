package github

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestRequestReview(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	if err := c.RequestReview(context.Background(), 4, "ann"); err != nil {
		t.Fatalf("RequestReview: %v", err)
	}
	want := []string{"pr", "edit", "4", "--repo", "o/r", "--add-reviewer", "ann"}
	if got := calls(t, dir); len(got) != 1 || !slices.Equal(got[0].Args, want) {
		t.Fatalf("gh calls = %+v, want %q", got, want)
	}
	put(t, dir, "edit-fail", "")
	if err := c.RequestReview(context.Background(), 4, "ann"); err == nil {
		t.Fatal("failing gh: want an error")
	}
}

func TestRequestReviewersAsksUsersAndTeamsInOneCall(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-POST-repos_o_r_pulls_6_requested_reviewers.http", "HTTP/2.0 201 Created\n\n{}")
	ctx := context.Background()
	if err := c.RequestReviewers(ctx, 6, []string{"ann", "bob"}, []string{"backend"}); err != nil {
		t.Fatalf("RequestReviewers: %v", err)
	}
	got := calls(t, dir)
	if len(got) != 1 {
		t.Fatalf("gh calls = %+v, want one", got)
	}
	for _, want := range []string{"reviewers[]=ann", "reviewers[]=bob", "team_reviewers[]=backend"} {
		if !slices.Contains(got[0].Args, want) {
			t.Errorf("gh args %q lack %q", got[0].Args, want)
		}
	}
	if err := c.RequestReviewers(ctx, 6, nil, nil); err != nil {
		t.Errorf("no one to ask: err = %v", err)
	}
	if n := len(calls(t, dir)); n != 1 {
		t.Errorf("no one to ask made %d calls in all, want still 1", n)
	}
	if err := c.RequestReviewers(ctx, 7, []string{"ann"}, nil); err == nil {
		t.Error("a pull request GitHub does not have: want an error")
	}
}

func TestCodeOwnersReadsTheFirstFileGitHubWouldUse(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	ctx := context.Background()
	if _, found, err := c.CodeOwners(ctx, "main"); err != nil || found {
		t.Fatalf("no CODEOWNERS: found %v err %v, want false and no error", found, err)
	}
	// "* @ann\n" in base64, as the contents API sends it, line-wrapped.
	put(t, dir, "api-GET-repos_o_r_contents_CODEOWNERS_ref_main.http", ok(`{"encoding":"base64","content":"KiBA\nYW5uCg==\n"}`))
	text, found, err := c.CodeOwners(ctx, "main")
	if err != nil || !found || text != "* @ann\n" {
		t.Fatalf("CodeOwners = %q, %v, %v; want the root file", text, found, err)
	}
	put(t, dir, "api-GET-repos_o_r_contents_.github_CODEOWNERS_ref_main.http", ok(`{"encoding":"base64","content":"KiBAYm9iCg=="}`))
	if text, _, _ := c.CodeOwners(ctx, "main"); text != "* @bob\n" {
		t.Errorf("CodeOwners = %q, want .github/CODEOWNERS first", text)
	}
}

func TestReviewDecisionReadsGitHubsDecision(t *testing.T) {
	t.Parallel()
	tests := []struct {
		body, want string
	}{
		{`{"data":{"repository":{"pullRequest":{"reviewDecision":"REVIEW_REQUIRED"}}}}`, "REVIEW_REQUIRED"},
		{`{"data":{"repository":{"pullRequest":{"reviewDecision":"APPROVED"}}}}`, "APPROVED"},
		{`{"data":{"repository":{"pullRequest":{"reviewDecision":null}}}}`, ""},
	}
	for _, tt := range tests {
		c, dir := fakeClient(t)
		put(t, dir, graphqlFile, ok(tt.body))
		got, err := c.ReviewDecision(context.Background(), 6)
		if err != nil || got != tt.want {
			t.Errorf("ReviewDecision = %q, %v; want %q", got, err, tt.want)
		}
		if args := calls(t, dir)[0].Args; !slices.Contains(args, "number=6") || !slices.Contains(args, "owner=o") || !slices.Contains(args, "name=r") {
			t.Errorf("gh args %q do not name o/r#6", args)
		}
	}
	c, dir := fakeClient(t)
	put(t, dir, graphqlFile, ok(`{"errors":[{"message":"Could not resolve to a PullRequest"}]}`))
	if _, err := c.ReviewDecision(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Errorf("GraphQL error: err = %v, want its message", err)
	}
}

func TestChangedFilesListsThePullRequestsFiles(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, filesFile, ok(`[{"filename":"a.go"},{"filename":"docs/b.md"}]`))
	files, err := c.ChangedFiles(context.Background(), 5)
	if err != nil || !slices.Equal(files, []string{"a.go", "docs/b.md"}) {
		t.Errorf("ChangedFiles = %v, %v", files, err)
	}
}
