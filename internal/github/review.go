package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// RequestReview asks reviewer, a GitHub login, to review a pull request.
func (c *Client) RequestReview(ctx context.Context, number int, reviewer string) error {
	_, err := c.gh(ctx, "", "pr", "edit", strconv.Itoa(number), "--repo", c.repo, "--add-reviewer", reviewer)
	if err != nil {
		return fmt.Errorf("ask %s to review pull request %d: %w", reviewer, number, err)
	}
	return nil
}

// RequestReviewers asks users (GitHub logins) and teams (slugs in the
// repo's organisation) to review a pull request, in one call. With no one
// to ask it does nothing.
func (c *Client) RequestReviewers(ctx context.Context, number int, users, teams []string) error {
	if len(users) == 0 && len(teams) == 0 {
		return nil
	}
	args := []string{"api", "-i", "-X", "POST"}
	for _, u := range users {
		args = append(args, "-f", "reviewers[]="+u)
	}
	for _, t := range teams {
		args = append(args, "-f", "team_reviewers[]="+t)
	}
	args = append(args, fmt.Sprintf("repos/%s/pulls/%d/requested_reviewers", c.repo, number))
	if _, err := c.api(ctx, args...); err != nil {
		return fmt.Errorf("ask %s to review pull request %d: %w", strings.Join(slices.Concat(users, teams), ", "), number, err)
	}
	return nil
}

// codeOwnersPaths are where GitHub looks for CODEOWNERS, in its order.
var codeOwnersPaths = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"}

// CodeOwners reads the repo's CODEOWNERS at ref from the first place GitHub
// looks for it; found is false when the repo has none.
func (c *Client) CodeOwners(ctx context.Context, ref string) (text string, found bool, err error) {
	for _, p := range codeOwnersPaths {
		var v struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		_, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/contents/%s?ref=%s", c.repo, p, url.QueryEscape(ref)), &v)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return "", false, fmt.Errorf("read %s: %w", p, err)
		}
		if v.Encoding != "base64" {
			return "", false, fmt.Errorf("read %s: GitHub sent it as %q, not base64", p, v.Encoding)
		}
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(v.Content, "\n", ""))
		if err != nil {
			return "", false, fmt.Errorf("read %s: %w", p, err)
		}
		return string(b), true, nil
	}
	return "", false, nil
}

const reviewDecisionQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) { reviewDecision } }
}`

// ReviewDecision is GitHub's review decision for a pull request: APPROVED,
// CHANGES_REQUESTED or REVIEW_REQUIRED, or empty when its branch rules
// require no review. Only GraphQL has it: REST's reviews cannot say a
// second approval or a code owner's is still wanted.
func (c *Client) ReviewDecision(ctx context.Context, number int) (string, error) {
	owner, name, _ := strings.Cut(c.repo, "/")
	r, err := c.api(ctx, "api", "-i", "-X", "POST", "-f", "query="+reviewDecisionQuery, "-f", "owner="+owner, "-f", "name="+name,
		"-F", "number="+strconv.Itoa(number), "graphql")
	if err != nil {
		return "", fmt.Errorf("review decision of pull request %d: %w", number, err)
	}
	var v struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewDecision *string `json:"reviewDecision"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(r.body), &v); err != nil {
		return "", fmt.Errorf("review decision of pull request %d: decode: %w", number, err)
	}
	if len(v.Errors) > 0 {
		return "", fmt.Errorf("review decision of pull request %d: %w", number, errors.New(v.Errors[0].Message))
	}
	if d := v.Data.Repository.PullRequest.ReviewDecision; d != nil {
		return *d, nil
	}
	return "", nil
}

// ChangedFiles lists the files a pull request changes.
func (c *Client) ChangedFiles(ctx context.Context, number int) ([]string, error) {
	return c.changedFiles(ctx, number)
}
