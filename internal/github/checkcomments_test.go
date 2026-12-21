package github

import (
	"context"
	"strings"
	"testing"
)

// The head h1 of pull request 5 was committed at 09:00; what was written
// on the pull request since then is read.
const (
	headCommitFile    = "api-GET-repos_o_r_commits_h1.http"
	sinceCommentsFile = "api-GET-repos_o_r_issues_5_comments_since_2026-11-28T09:00:00Z_per_page_100.http"
	sinceInlineFile   = "api-GET-repos_o_r_pulls_5_comments_since_2026-11-28T09:00:00Z_per_page_100.http"
	headCommit        = `{"sha":"h1","commit":{"committer":{"date":"2026-11-28T09:00:00Z"}}}`
)

func TestCheckComments(t *testing.T) {
	t.Parallel()
	actions := `"user":{"login":"github-actions[bot]","type":"Bot"}`
	claude := `"user":{"login":"claude[bot]","type":"Bot"}`
	other := `"user":{"login":"codecov[bot]","type":"Bot"}`
	person := `"user":{"login":"naresh","type":"User"}`
	blocking := "## Review\\n\\n<!--REVIEW-FINDINGS {\\\"status\\\":\\\"BLOCKING\\\",\\\"must_fix\\\":[\\\"AC 3 has no test\\\"]}-->"
	tests := []struct {
		name                      string
		check                     FailedCheck
		comments, reviews, inline string
		want                      []string // each must appear in the joined result
		not                       []string // none may appear
	}{
		{name: "an Actions review's blocking comment, any bot's, since the head",
			check: FailedCheck{Name: "Claude review", JobID: 9, App: "github-actions"},
			comments: `[{"body":"` + blocking + `",` + claude + `,"updated_at":"2026-11-28T10:03:00Z","html_url":"c1"},` +
				`{"body":"a person's note",` + person + `,"updated_at":"2026-11-28T10:04:00Z","html_url":"c2"}]`,
			reviews: `[{"body":"an old review",` + actions + `,"submitted_at":"2026-11-28T08:00:00Z","state":"COMMENTED"},` +
				`{"body":"changes requested: AC 2",` + actions + `,"submitted_at":"2026-11-28T10:04:30Z","state":"CHANGES_REQUESTED","html_url":"r1"}]`,
			inline: `[{"body":"missing nil check",` + claude + `,"updated_at":"2026-11-28T10:04:40Z","path":"a/b.go","line":12,"html_url":"i1"}]`,
			want:   []string{"AC 3 has no test", "BLOCKING", "changes requested: AC 2", "missing nil check", "a/b.go:12"},
			not:    []string{"a person's note", "an old review"}},
		{name: "another app's check: only that app's own comments",
			check:    FailedCheck{Name: "review", App: "claude"},
			comments: `[{"body":"from claude",` + claude + `,"updated_at":"2026-11-28T10:00:00Z"},{"body":"from codecov",` + other + `,"updated_at":"2026-11-28T10:01:00Z"}]`,
			reviews:  `[]`, inline: `[]`,
			want: []string{"from claude"}, not: []string{"from codecov"}},
		{name: "nothing by the check's author",
			check:    FailedCheck{Name: "test", JobID: 7, App: "github-actions"},
			comments: `[{"body":"a person",` + person + `,"updated_at":"2026-11-28T10:00:00Z"}]`, reviews: `[]`, inline: `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, dir := fakeClient(t)
			put(t, dir, "api-GET-repos_o_r_pulls_5.http", ok(ciPull))
			put(t, dir, headCommitFile, ok(headCommit))
			put(t, dir, sinceCommentsFile, ok(tt.comments))
			put(t, dir, reviewsFile, ok(tt.reviews))
			put(t, dir, sinceInlineFile, ok(tt.inline))
			got, err := c.CheckComments(context.Background(), 5, tt.check)
			if err != nil {
				t.Fatalf("CheckComments: %v", err)
			}
			if len(tt.want) == 0 && len(got) != 0 {
				t.Errorf("CheckComments = %q, want none", got)
			}
			holds(t, got, tt.want, tt.not)
		})
	}
}

// holds checks got, joined, holds each of want and none of not.
func holds(t *testing.T, got, want, not []string) {
	t.Helper()
	all := strings.Join(got, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("CheckComments = %q, want it to hold %q", got, w)
		}
	}
	for _, n := range not {
		if strings.Contains(all, n) {
			t.Errorf("CheckComments = %q, want no %q", got, n)
		}
	}
}

// A comment over the size limit is cut, with a note saying where the rest
// is; past maxPosts, the older ones are left out with a note.
func TestCheckCommentsCutsLongOnesAndSaysWhereTheRestIs(t *testing.T) {
	t.Parallel()
	c, dir := fakeClient(t)
	put(t, dir, "api-GET-repos_o_r_pulls_5.http", ok(ciPull))
	put(t, dir, headCommitFile, ok(headCommit))
	bot := `"user":{"login":"github-actions[bot]","type":"Bot"}`
	long := strings.Repeat("x", commentBytes+500)
	var cs []string
	cs = append(cs, `{"body":"`+long+`",`+bot+`,"updated_at":"2026-11-28T10:00:00Z","html_url":"https://github.com/o/r/pull/5#c-long"}`)
	for i := range maxPosts {
		cs = append(cs, `{"body":"later `+string(rune('a'+i))+`",`+bot+`,"updated_at":"2026-11-28T10:0`+string(rune('1'+i))+`:00Z"}`)
	}
	put(t, dir, sinceCommentsFile, ok("["+strings.Join(cs, ",")+"]"))
	put(t, dir, reviewsFile, ok(`[]`))
	put(t, dir, sinceInlineFile, ok(`[]`))
	got, err := c.CheckComments(context.Background(), 5, FailedCheck{Name: "review", JobID: 9, App: "github-actions"})
	if err != nil {
		t.Fatalf("CheckComments: %v", err)
	}
	if len(got) != maxPosts+1 || !strings.Contains(got[0], "1 older") || !strings.Contains(got[0], "u5") {
		t.Errorf("CheckComments = %q, want a note of the older one left out and where it is, then %d posts", got, maxPosts)
	}

	c2, dir2 := fakeClient(t)
	put(t, dir2, "api-GET-repos_o_r_pulls_5.http", ok(ciPull))
	put(t, dir2, headCommitFile, ok(headCommit))
	put(t, dir2, sinceCommentsFile, ok("["+cs[0]+"]"))
	put(t, dir2, reviewsFile, ok(`[]`))
	put(t, dir2, sinceInlineFile, ok(`[]`))
	got, err = c2.CheckComments(context.Background(), 5, FailedCheck{Name: "review", JobID: 9, App: "github-actions"})
	if err != nil || len(got) != 1 {
		t.Fatalf("CheckComments = %q, %v; want one", got, err)
	}
	if len(got[0]) > commentBytes+400 || !strings.Contains(got[0], "cut") || !strings.Contains(got[0], "https://github.com/o/r/pull/5#c-long") {
		t.Errorf("long comment = %d bytes ending %q, want it cut with a note naming where the rest is", len(got[0]), got[0][max(0, len(got[0])-200):])
	}
}
