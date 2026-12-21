package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// EditTitle sets a pull request's title, as afm does when a CI check
// refuses the one it has.
func (c *Client) EditTitle(ctx context.Context, number int, title string) error {
	if _, err := c.gh(ctx, "", "pr", "edit", strconv.Itoa(number), "--repo", c.repo, "--title", title); err != nil {
		return fmt.Errorf("retitle pull request %d: %w", number, err)
	}
	return nil
}

// EditBody replaces pull request number's description, given on stdin so a
// long one never meets the command line's limits.
func (c *Client) EditBody(ctx context.Context, number int, body string) error {
	if _, err := c.gh(ctx, body, "pr", "edit", strconv.Itoa(number), "--repo", c.repo, "--body-file", "-"); err != nil {
		return fmt.Errorf("edit the description of pull request %d: %w", number, err)
	}
	return nil
}

// PullCommits are the subjects of a pull request's commits, oldest first.
// Only the first 100 are read; a pull request afm opens has far fewer.
func (c *Client) PullCommits(ctx context.Context, number int) ([]string, error) {
	var v []struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if _, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/pulls/%d/commits?per_page=100", c.repo, number), &v); err != nil {
		return nil, fmt.Errorf("commits of pull request %d: %w", number, err)
	}
	out := make([]string, len(v))
	for i, cm := range v {
		out[i], _, _ = strings.Cut(cm.Commit.Message, "\n")
	}
	return out, nil
}
