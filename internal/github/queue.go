package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// branchRule is one rule GitHub applies to a branch. Strict is set on a
// required_status_checks rule that wants checks to pass on a head holding
// the branch's newest commit.
type branchRule struct {
	Type       string `json:"type"`
	Parameters struct {
		Strict bool `json:"strict_required_status_checks_policy"`
	} `json:"parameters"`
}

// MergeQueue is whether the rules on branch include a merge queue, which
// keeps the pull requests into it in order itself. A branch GitHub does not
// know has none.
func (c *Client) MergeQueue(ctx context.Context, branch string) (bool, error) {
	rules, err := c.branchRules(ctx, branch)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(rules, func(r branchRule) bool { return r.Type == "merge_queue" }), nil
}

// StrictChecks is whether the rules on branch require a pull request's
// status checks to pass on a head holding the branch's newest commit, so
// GitHub merges only a pull request up to date with it. A branch GitHub
// does not know requires none.
func (c *Client) StrictChecks(ctx context.Context, branch string) (bool, error) {
	rules, err := c.branchRules(ctx, branch)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(rules, func(r branchRule) bool {
		return r.Type == "required_status_checks" && r.Parameters.Strict
	}), nil
}

// branchRules are the rules GitHub applies to branch, from every ruleset
// that targets it; none for a branch it does not know.
func (c *Client) branchRules(ctx context.Context, branch string) ([]branchRule, error) {
	if !branchPattern.MatchString(branch) {
		return nil, fmt.Errorf("read branch rules: %q is not a branch name", branch)
	}
	var rules []branchRule
	_, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/rules/branches/%s", c.repo, url.PathEscape(branch)), &rules)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("read the rules of branch %s: %w", branch, err)
	}
	return rules, nil
}
