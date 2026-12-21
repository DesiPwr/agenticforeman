package github

import (
	"context"
	"fmt"
	"net/url"
)

// BranchHead is the commit a branch's tip is at now, or an error wrapping
// ErrNotFound when the repo has no such branch.
func (c *Client) BranchHead(ctx context.Context, branch string) (string, error) {
	if !branchPattern.MatchString(branch) {
		return "", fmt.Errorf("read branch: %q is not a branch name", branch)
	}
	var v struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/branches/%s", c.repo, url.PathEscape(branch)), &v); err != nil {
		return "", fmt.Errorf("read branch %s: %w", branch, err)
	}
	return v.Commit.SHA, nil
}

// Behind is how many commits of base the commit head lacks: zero when head
// already contains base, so CI that ran on head ran on base's code too.
// Only the count is wanted, so the comparison lists one commit.
func (c *Client) Behind(ctx context.Context, base, head string) (int, error) {
	var v struct {
		BehindBy int `json:"behind_by"`
	}
	path := fmt.Sprintf("repos/%s/compare/%s...%s?per_page=1", c.repo, url.PathEscape(base), url.PathEscape(head))
	if _, err := c.getJSON(ctx, path, &v); err != nil {
		return 0, fmt.Errorf("compare %s with %s: %w", head, base, err)
	}
	return v.BehindBy, nil
}

// FailedLogs are the failed checks on commit sha, such as a red base
// branch's tip, each Actions job with its log's failure lines and the
// other failed jobs of its workflow run, as CIStatus gives a pull
// request's. A log's end is often the runner's cleanup, so the failures
// are quoted wherever they are, and the end only when none is marked. As
// in BaseChecks, a run no push or merge queue started is left out, so afm
// neither diagnoses nor re-runs a person's manual deploy.
func (c *Client) FailedLogs(ctx context.Context, sha string) ([]FailedCheck, error) {
	checks, _, err := c.baseChecks(ctx, sha)
	if err != nil {
		return nil, err
	}
	var out []FailedCheck
	for _, ch := range checks {
		if !ch.failed {
			continue
		}
		f := FailedCheck{Name: ch.name, JobID: ch.jobID, Started: ch.started, Completed: ch.completed}
		if f.JobID != 0 {
			f.Log = c.logFailures(ctx, f.JobID, logBytes)
		}
		out = append(out, f)
	}
	c.addRelated(ctx, out, checks, func(ctx context.Context, jobID int64, size int) (string, string) {
		return c.logFailures(ctx, jobID, size), ""
	})
	return out, nil
}

// UpdateBranch asks GitHub to merge the base into a pull request's branch
// with a merge commit, never a rebase, so its CI runs on a head that
// contains the base. head is the head afm checked: GitHub refuses when the
// branch moved since. GitHub does the merge after it answers, so the new
// head shows on a later read.
func (c *Client) UpdateBranch(ctx context.Context, number int, head string) error {
	if head == "" {
		return fmt.Errorf("update pull request %d: the head commit that was checked is required", number)
	}
	path := fmt.Sprintf("repos/%s/pulls/%d/update-branch", c.repo, number)
	if _, err := c.api(ctx, "api", "-i", "-X", "PUT", "-f", "expected_head_sha="+head, path); err != nil {
		return fmt.Errorf("update pull request %d with its base: %w", number, err)
	}
	return nil
}
