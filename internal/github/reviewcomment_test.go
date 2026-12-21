package github

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	commentsFile = "api-GET-repos_o_r_issues_5_comments_since_2026-11-28T10:00:00Z_per_page_100.http"
	reviewsFile  = "api-GET-repos_o_r_pulls_5_reviews_per_page_100.http"
)

// reviewCheck is a review check that ran from 10:00 to 10:05.
var reviewCheck = FailedCheck{Name: "Claude review", JobID: 9,
	Started: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC), Completed: time.Date(2026, 11, 28, 10, 5, 0, 0, time.UTC)}

func TestCIStatusSaysWhenAFailedCheckRan(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	setCI(t, dir, `[]`, `{"check_runs":[{"id":9,"name":"Claude review","status":"completed","conclusion":"failure",`+
		`"started_at":"2026-11-28T10:00:00Z","completed_at":"2026-11-28T10:05:00Z","app":{"slug":"github-actions"}}]}`, noStatuses)
	put(t, dir, filesFile, ok(`[]`))
	st, err := c.CIStatus(context.Background(), 5, nil)
	if err != nil {
		t.Fatalf("CIStatus: %v", err)
	}
	if len(st.Failed) != 1 || !st.Failed[0].Started.Equal(reviewCheck.Started) || !st.Failed[0].Completed.Equal(reviewCheck.Completed) {
		t.Errorf("Failed = %+v, want the check's start and end", st.Failed)
	}
}

func TestReviewComment(t *testing.T) {
	t.Parallel()
	bot := `"user":{"login":"claude[bot]","type":"Bot"}`
	person := `"user":{"login":"naresh","type":"User"}`
	tests := []struct {
		name     string
		comments string
		reviews  string
		want     string // empty wants an error
	}{
		{name: "the newest bot comment while the check ran",
			comments: `[{"body":"old verdict",` + bot + `,"updated_at":"2026-11-28T09:00:00Z"},` +
				`{"body":"needs work: AC 3",` + bot + `,"updated_at":"2026-11-28T10:03:00Z"},` +
				`{"body":"a person's note",` + person + `,"updated_at":"2026-11-28T10:04:00Z"}]`,
			reviews: `[]`, want: "needs work: AC 3"},
		{name: "a review newer than any comment",
			comments: `[{"body":"started",` + bot + `,"updated_at":"2026-11-28T10:01:00Z"}]`,
			reviews: `[{"body":"changes requested: AC 2",` + bot + `,"submitted_at":"2026-11-28T10:04:30Z"},` +
				`{"body":"later, by a person",` + person + `,"submitted_at":"2026-11-28T10:04:50Z"}]`,
			want: "changes requested: AC 2"},
		{name: "a comment just after the check ended",
			comments: `[{"body":"posted on the way out",` + bot + `,"updated_at":"2026-11-28T10:05:20Z"}]`, reviews: `[]`,
			want: "posted on the way out"},
		{name: "nothing by a bot while the check ran",
			comments: `[{"body":"long after",` + bot + `,"updated_at":"2026-11-28T11:00:00Z"}]`,
			reviews:  `[{"body":"a person",` + person + `,"submitted_at":"2026-11-28T10:02:00Z"}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, dir := fakeClient(t)
			put(t, dir, commentsFile, ok(tt.comments))
			put(t, dir, reviewsFile, ok(tt.reviews))
			got, err := c.ReviewComment(context.Background(), 5, reviewCheck)
			if tt.want == "" {
				if err == nil {
					t.Errorf("ReviewComment = %q, want an error", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("ReviewComment = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestReviewCommentIsCut(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	long := "verdict: needs-work " + strings.Repeat("é", commentBytes)
	put(t, dir, commentsFile, ok(`[{"body":"`+long+`","user":{"login":"github-actions[bot]","type":"Bot"},"updated_at":"2026-11-28T10:02:00Z"}]`))
	put(t, dir, reviewsFile, ok(`[]`))
	got, err := c.ReviewComment(context.Background(), 5, reviewCheck)
	if err != nil {
		t.Fatalf("ReviewComment: %v", err)
	}
	if !strings.HasPrefix(got, "verdict: needs-work") || !strings.Contains(got, "(cut") || len(got) > commentBytes+100 {
		t.Errorf("ReviewComment is %d bytes starting %q, want its start, cut near %d bytes", len(got), got[:min(30, len(got))], commentBytes)
	}
	if !utf8.ValidString(got) {
		t.Errorf("cut comment is not valid UTF-8")
	}
}

func TestReviewCommentOfACheckWithNoStart(t *testing.T) {
	t.Parallel()
	c, _ := fakeClient(t)
	if _, err := c.ReviewComment(context.Background(), 5, FailedCheck{Name: "review"}); err == nil {
		t.Error("ReviewComment of a check with no start succeeded; it cannot tell its comment apart")
	}
}
