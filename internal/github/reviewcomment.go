package github

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// commentBytes is how much of a review's comment a builder is shown: room
// for a verdict and its findings, not a whole transcript.
const commentBytes = 8000

// commentGrace is how long after a check ended a comment still counts as
// its: a workflow may post on its way out, and clocks differ a little.
const commentGrace = time.Minute

// prComment is a pull request comment or review, as ReviewComment needs it.
type prComment struct {
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Updated   time.Time `json:"updated_at"`
	Submitted time.Time `json:"submitted_at"`
}

// at is when the comment was last written: a review's submission, or a
// comment's last edit, as a review bot often edits one comment in place.
func (p prComment) at() time.Time {
	if !p.Submitted.IsZero() {
		return p.Submitted
	}
	return p.Updated
}

// ReviewComment returns the newest comment or review on pull request number
// that check's workflow wrote, cut to commentBytes. A workflow writes as a
// bot (github-actions or the app whose token it holds), so it is the newest
// one by a bot while the check ran. Only the first 100 reviews are read.
func (c *Client) ReviewComment(ctx context.Context, number int, check FailedCheck) (string, error) {
	if check.Started.IsZero() {
		return "", fmt.Errorf("comment of check %s: GitHub did not say when it ran, so its comment cannot be told apart", check.Name)
	}
	since := check.Started.UTC().Format(time.RFC3339)
	var comments, reviews []prComment
	if _, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/issues/%d/comments?since=%s&per_page=100", c.repo, number, since), &comments); err != nil {
		return "", fmt.Errorf("comments on pull request %d: %w", number, err)
	}
	if _, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", c.repo, number), &reviews); err != nil {
		return "", fmt.Errorf("reviews of pull request %d: %w", number, err)
	}
	end := check.Completed.Add(commentGrace)
	var best *prComment
	for _, p := range append(comments, reviews...) {
		at := p.at()
		if p.User.Type != "Bot" || at.Before(check.Started) || (!check.Completed.IsZero() && at.After(end)) {
			continue
		}
		if best == nil || at.After(best.at()) {
			best = &p
		}
	}
	if best == nil {
		return "", errors.New("no comment or review by a bot while the check ran")
	}
	return cut(best.Body), nil
}

// cut keeps the start of a comment, where a review puts its verdict, on a
// whole character.
func cut(s string) string {
	if len(s) <= commentBytes {
		return s
	}
	n := commentBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + fmt.Sprintf("\n\n(cut: the comment is %d bytes; afm shows the first %d)", len(s), n)
}
