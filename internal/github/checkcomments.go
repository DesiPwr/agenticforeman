package github

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// maxPosts is how many of a check author's comments and reviews a builder
// is shown, the newest: a bot that writes on every push would otherwise
// fill the prompt with verdicts on code that is gone.
const maxPosts = 5

// post is a pull request comment, review or inline review comment, as
// CheckComments reads it.
type post struct {
	prComment
	URL   string `json:"html_url"`
	State string `json:"state"`
	Path  string `json:"path"`
	Line  int    `json:"line"`
	kind  string
}

// CheckComments returns what check's author wrote on pull request number
// since its head commit was made: its comments, reviews and inline review
// comments, oldest first, each cut to commentBytes with a note saying
// where the rest is. A review's findings are there, not in its log, and
// afm reads them with its own access so the builder need not.
//
// The author is the app that made the check run. An Actions job writes
// as whatever token its workflow holds (github-actions, or an app such as
// claude), so for one, and for a commit status, any bot counts.
func (c *Client) CheckComments(ctx context.Context, number int, check FailedCheck) ([]string, error) {
	p, _, err := c.pull(ctx, number)
	if err != nil {
		return nil, err
	}
	since, err := c.commitTime(ctx, p.HeadSHA)
	if err != nil {
		return nil, err
	}
	posts, err := c.postsSince(ctx, number, since)
	if err != nil {
		return nil, err
	}
	posts = slices.DeleteFunc(posts, func(x post) bool {
		return strings.TrimSpace(x.Body) == "" || x.at().Before(since) || !byAuthor(x, check.App)
	})
	slices.SortStableFunc(posts, func(a, b post) int { return a.at().Compare(b.at()) })
	var out []string
	if n := len(posts) - maxPosts; n > 0 {
		out = append(out, fmt.Sprintf("(%d older comments or reviews by this check's author are not shown; all are on %s)", n, p.URL))
		posts = posts[n:]
	}
	for _, x := range posts {
		out = append(out, x.String())
	}
	return out, nil
}

// String is a post as a builder is shown it: who wrote what, when, where.
func (p post) String() string {
	head := fmt.Sprintf("%s by %s at %s", p.kind, p.User.Login, p.at().UTC().Format(time.RFC3339))
	switch {
	case p.Path != "" && p.Line > 0:
		head += fmt.Sprintf(", on %s:%d", p.Path, p.Line)
	case p.Path != "":
		head += ", on " + p.Path
	}
	if p.State != "" {
		head += " (" + p.State + ")"
	}
	return head + ":\n\n" + cutAt(p.Body, p.URL)
}

// byAuthor reports whether p was written by the app that made the check.
func byAuthor(p post, app string) bool {
	if app == "" || app == "github-actions" {
		return p.User.Type == "Bot"
	}
	return strings.EqualFold(p.User.Login, app+"[bot]")
}

// commitTime is when commit sha was made, which is no later than it was
// pushed: GitHub keeps no push time for a commit.
func (c *Client) commitTime(ctx context.Context, sha string) (time.Time, error) {
	var v struct {
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if _, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/commits/%s", c.repo, sha), &v); err != nil {
		return time.Time{}, fmt.Errorf("commit %s: %w", sha, err)
	}
	if v.Commit.Committer.Date.IsZero() {
		return time.Time{}, fmt.Errorf("commit %s: GitHub did not say when it was made", sha)
	}
	return v.Commit.Committer.Date, nil
}

// postsSince reads pull request number's comments and inline review
// comments changed since, and its reviews (GitHub filters those by no
// time). Only the first 100 of each are read.
func (c *Client) postsSince(ctx context.Context, number int, since time.Time) ([]post, error) {
	at := since.UTC().Format(time.RFC3339)
	reads := []struct{ kind, path string }{
		{"Comment", fmt.Sprintf("repos/%s/issues/%d/comments?since=%s&per_page=100", c.repo, number, at)},
		{"Review", fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", c.repo, number)},
		{"Inline review comment", fmt.Sprintf("repos/%s/pulls/%d/comments?since=%s&per_page=100", c.repo, number, at)},
	}
	var out []post
	for _, r := range reads {
		var v []post
		if _, err := c.getJSON(ctx, r.path, &v); err != nil {
			return nil, fmt.Errorf("%ss on pull request %d: %w", strings.ToLower(r.kind), number, err)
		}
		for i := range v {
			v[i].kind = r.kind
		}
		out = append(out, v...)
	}
	return out, nil
}

// cutAt is cut, with the note naming url as where the rest is.
func cutAt(s, url string) string {
	c := cut(s)
	if c == s {
		return s
	}
	return c + fmt.Sprintf(" The whole of it is at %s.", cmp.Or(url, "the pull request"))
}
