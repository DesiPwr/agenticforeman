package github

import (
	"context"
	"slices"
	"strings"
	"testing"
)

const (
	changesReviewsFile = "api-GET-repos_o_r_pulls_6_reviews_per_page_100.http"
	graphqlFile        = "api-POST-graphql.http"
)

// changesGraph is the review threads and reviews GitHub's GraphQL API
// returns for pull request 6: ann asked for changes twice, the second
// standing; bob approved; one thread is resolved and one was answered skip.
const changesGraph = `{"data":{"repository":{"pullRequest":{
"reviews":{"nodes":[
 {"databaseId":10,"author":{"login":"ann"},"state":"CHANGES_REQUESTED","body":"first pass","url":"https://github.com/o/r/pull/6#pullrequestreview-10"},
 {"databaseId":11,"author":{"login":"bob"},"state":"APPROVED","body":"fine","url":"u11"},
 {"databaseId":12,"author":{"login":"ann"},"state":"COMMENTED","body":"a note","url":"u12"},
 {"databaseId":13,"author":{"login":"ann"},"state":"CHANGES_REQUESTED","body":"Please rename and test it.","url":"https://github.com/o/r/pull/6#pullrequestreview-13"}
]},
"reviewThreads":{"nodes":[
 {"isResolved":false,"path":"a.go","line":12,"originalLine":10,"comments":{"nodes":[
  {"databaseId":100,"author":{"login":"ann"},"body":"rename this"},
  {"databaseId":101,"author":{"login":"cid"},"body":"agreed, call it Total"}]}},
 {"isResolved":true,"path":"b.go","line":3,"originalLine":3,"comments":{"nodes":[
  {"databaseId":200,"author":{"login":"ann"},"body":"already done"}]}},
 {"isResolved":false,"path":"c.go","line":7,"originalLine":7,"comments":{"nodes":[
  {"databaseId":300,"author":{"login":"ann"},"body":"maybe split this"},
  {"databaseId":301,"author":{"login":"ann"},"body":" Skip. "}]}},
 {"isResolved":false,"path":"d_test.go","line":null,"originalLine":40,"comments":{"nodes":[
  {"databaseId":400,"author":{"login":"ann"},"body":"add a case for zero"}]}}
]}}}}}`

func TestChangeRequestReadsStandingReviewsAndOpenComments(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, changesReviewsFile, ok(`[{"user":{"login":"ann"},"state":"CHANGES_REQUESTED"}]`))
	put(t, dir, graphqlFile, ok(changesGraph))
	got, err := c.ChangeRequest(context.Background(), 6)
	if err != nil {
		t.Fatalf("ChangeRequest: %v", err)
	}
	if len(got.Reviews) != 1 || got.Reviews[0].ID != 13 || got.Reviews[0].Author != "ann" ||
		got.Reviews[0].Body != "Please rename and test it." || !strings.HasSuffix(got.Reviews[0].URL, "review-13") {
		t.Errorf("Reviews = %+v, want ann's standing review 13 only", got.Reviews)
	}
	want := []LineComment{
		{ID: 100, Author: "ann", Path: "a.go", Line: 12, Body: "rename this\n\ncid replied: agreed, call it Total"},
		{ID: 400, Author: "ann", Path: "d_test.go", Line: 40, Body: "add a case for zero"},
	}
	if !slices.Equal(got.Comments, want) {
		t.Errorf("Comments = %+v,\nwant %+v (resolved and skipped threads left out)", got.Comments, want)
	}
	var query string
	for _, cl := range calls(t, dir) {
		if slices.Contains(cl.Args, "graphql") {
			query = strings.Join(cl.Args, " ")
		}
	}
	for _, w := range []string{"owner=o", "name=r", "number=6"} {
		if !strings.Contains(query, w) {
			t.Errorf("GraphQL call %q does not pass %s", query, w)
		}
	}
}

func TestChangeRequestWithNoneStandingSkipsGraphQL(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, changesReviewsFile, ok(`[{"user":{"login":"ann"},"state":"CHANGES_REQUESTED"},{"user":{"login":"ann"},"state":"APPROVED"}]`))
	got, err := c.ChangeRequest(context.Background(), 6)
	if err != nil || len(got.Reviews) != 0 || len(got.Comments) != 0 {
		t.Fatalf("ChangeRequest = %+v, %v; want nothing standing", got, err)
	}
	for _, cl := range calls(t, dir) {
		if slices.Contains(cl.Args, "graphql") {
			t.Errorf("called GraphQL %q with no changes requested", cl.Args)
		}
	}
}

func TestChangeRequestGraphQLError(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, changesReviewsFile, ok(`[{"user":{"login":"ann"},"state":"CHANGES_REQUESTED"}]`))
	put(t, dir, graphqlFile, ok(`{"errors":[{"message":"Something went wrong"}]}`))
	if _, err := c.ChangeRequest(context.Background(), 6); err == nil || !strings.Contains(err.Error(), "Something went wrong") {
		t.Fatalf("ChangeRequest error = %v, want GraphQL's message", err)
	}
}

func TestCommentOnPRAndRerequestReview(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-POST-repos_o_r_issues_6_comments.http", "HTTP/2.0 201 Created\n\n{}")
	put(t, dir, "api-POST-repos_o_r_pulls_6_requested_reviewers.http", "HTTP/2.0 201 Created\n\n{}")
	ctx := context.Background()
	if err := c.CommentOnPR(ctx, 6, "@ann done"); err != nil {
		t.Fatalf("CommentOnPR: %v", err)
	}
	if err := c.RerequestReview(ctx, 6, "ann"); err != nil {
		t.Fatalf("RerequestReview: %v", err)
	}
	got := calls(t, dir)
	if len(got) != 2 || !slices.Contains(got[0].Args, "body=@ann done") || !slices.Contains(got[1].Args, "reviewers[]=ann") {
		t.Errorf("gh calls = %+v, want the comment then the review request", got)
	}
	if err := c.CommentOnPR(ctx, 7, "x"); err == nil {
		t.Error("a pull request GitHub does not have: want an error")
	}
	if err := c.RerequestReview(ctx, 7, "ann"); err == nil {
		t.Error("a pull request GitHub does not have: want an error")
	}
}
