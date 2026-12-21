package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ChangeRequest is what people still ask to change on a pull request: each
// reviewer's standing changes-requested review, oldest first, and every
// review comment still open.
type ChangeRequest struct {
	Reviews  []ChangeReview
	Comments []LineComment
}

// ChangeReview is one reviewer's changes-requested review.
type ChangeReview struct {
	ID     int64
	Author string
	Body   string
	URL    string
}

// LineComment is an open review thread on a line: its first comment, with
// any replies after it in Body.
type LineComment struct {
	ID     int64
	Author string
	Path   string
	Line   int
	Body   string
}

// changesQuery reads a pull request's reviews and review threads. Only the
// first 100 of each, and 100 comments a thread, are read; a pull request
// afm opens has far fewer.
const changesQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(first: 100) { nodes { databaseId author { login } state body url } }
      reviewThreads(first: 100) { nodes { isResolved path line originalLine
        comments(first: 100) { nodes { databaseId author { login } body } } } }
    }
  }
}`

type graphAuthor struct {
	Login string `json:"login"`
}

type graphChanges struct {
	Data struct {
		Repository struct {
			PullRequest struct {
				Reviews struct {
					Nodes []graphReview `json:"nodes"`
				} `json:"reviews"`
				Threads struct {
					Nodes []graphThread `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type graphReview struct {
	ID     int64       `json:"databaseId"`
	Author graphAuthor `json:"author"`
	State  string      `json:"state"`
	Body   string      `json:"body"`
	URL    string      `json:"url"`
}

type graphThread struct {
	Resolved     bool   `json:"isResolved"`
	Path         string `json:"path"`
	Line         *int   `json:"line"`
	OriginalLine int    `json:"originalLine"`
	Comments     struct {
		Nodes []struct {
			ID     int64       `json:"databaseId"`
			Author graphAuthor `json:"author"`
			Body   string      `json:"body"`
		} `json:"nodes"`
	} `json:"comments"`
}

// ChangeRequest reads what people still ask to change on pull request
// number. The reviews come first through REST, whose unchanged answer costs
// nothing against the rate limit, so the GraphQL read, which REST cannot
// replace as only GraphQL says whether a thread is resolved, runs only
// while someone asks for changes.
func (c *Client) ChangeRequest(ctx context.Context, number int) (ChangeRequest, error) {
	a, err := c.Reviews(ctx, number)
	if err != nil || len(a.ChangesRequested) == 0 {
		return ChangeRequest{}, err
	}
	owner, name, _ := strings.Cut(c.repo, "/")
	r, err := c.api(ctx, "api", "-i", "-X", "POST", "-f", "query="+changesQuery, "-f", "owner="+owner, "-f", "name="+name,
		"-F", "number="+strconv.Itoa(number), "graphql")
	if err != nil {
		return ChangeRequest{}, fmt.Errorf("review threads of pull request %d: %w", number, err)
	}
	var v graphChanges
	if err := json.Unmarshal([]byte(r.body), &v); err != nil {
		return ChangeRequest{}, fmt.Errorf("review threads of pull request %d: decode: %w", number, err)
	}
	if len(v.Errors) > 0 {
		return ChangeRequest{}, fmt.Errorf("review threads of pull request %d: %w", number, errors.New(v.Errors[0].Message))
	}
	pr := v.Data.Repository.PullRequest
	out := ChangeRequest{Reviews: standing(pr.Reviews.Nodes)}
	for _, t := range pr.Threads.Nodes {
		if lc, open := t.open(); open {
			out.Comments = append(out.Comments, lc)
		}
	}
	return out, nil
}

// standing are the changes-requested reviews still standing, counted as
// Reviews counts them: a reviewer's latest verdict stands, a comment leaves
// it as it was and a dismissal clears it.
func standing(reviews []graphReview) []ChangeReview {
	latest := map[string]int{}
	var order []string
	for i, rv := range reviews {
		switch rv.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			if _, seen := latest[rv.Author.Login]; !seen {
				order = append(order, rv.Author.Login)
			}
			latest[rv.Author.Login] = i
		}
	}
	var out []ChangeReview
	for _, who := range order {
		if rv := reviews[latest[who]]; rv.State == "CHANGES_REQUESTED" {
			out = append(out, ChangeReview{ID: rv.ID, Author: who, Body: strings.TrimSpace(rv.Body), URL: rv.URL})
		}
	}
	return out
}

// open is the thread as a LineComment, and false when it is resolved,
// empty, or someone replied "skip" to it.
func (t graphThread) open() (LineComment, bool) {
	cs := t.Comments.Nodes
	if t.Resolved || len(cs) == 0 {
		return LineComment{}, false
	}
	line := t.OriginalLine
	if t.Line != nil {
		line = *t.Line
	}
	parts := []string{strings.TrimSpace(cs[0].Body)}
	for _, r := range cs[1:] {
		body := strings.TrimSpace(r.Body)
		if isSkip(body) {
			return LineComment{}, false
		}
		parts = append(parts, r.Author.Login+" replied: "+body)
	}
	return LineComment{ID: cs[0].ID, Author: cs[0].Author.Login, Path: t.Path, Line: line, Body: strings.Join(parts, "\n\n")}, true
}

// isSkip reports whether a reply says to leave its thread out: "skip", in
// any case, with trailing punctuation.
func isSkip(body string) bool {
	return strings.EqualFold(strings.TrimRight(body, ".! "), "skip")
}

// CommentOnPR leaves a comment on a pull request's conversation.
func (c *Client) CommentOnPR(ctx context.Context, number int, body string) error {
	if _, err := c.api(ctx, "api", "-i", "-X", "POST", "-f", "body="+body, fmt.Sprintf("repos/%s/issues/%d/comments", c.repo, number)); err != nil {
		return fmt.Errorf("comment on pull request %d: %w", number, err)
	}
	return nil
}

// RerequestReview asks reviewer, a GitHub login who already reviewed, to
// review a pull request again, through the REST call GitHub documents for
// requesting reviewers.
func (c *Client) RerequestReview(ctx context.Context, number int, reviewer string) error {
	if _, err := c.api(ctx, "api", "-i", "-X", "POST", "-f", "reviewers[]="+reviewer,
		fmt.Sprintf("repos/%s/pulls/%d/requested_reviewers", c.repo, number)); err != nil {
		return fmt.Errorf("ask %s to review pull request %d again: %w", reviewer, number, err)
	}
	return nil
}
