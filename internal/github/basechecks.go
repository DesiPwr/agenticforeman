package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// baseEvents are the workflow events whose runs say whether a base commit
// is green: those a push to it or a merge queue starts. A person's manual
// run, a schedule or a dispatch from elsewhere runs on the base too, but a
// deploy that exits 1 with nothing to deploy says nothing about the merge
// that made the commit.
var baseEvents = map[string]bool{"push": true, "merge_group": true}

// BaseChecks reads a base commit's CI as Checks does, counting of its
// Actions runs only those a push or merge queue started; the rest are named
// in Ignored. A run whose workflow event is not known (another app's, one
// past the first 100 workflow runs, or any when GitHub will not show the
// workflow runs) counts, as it does for Checks.
func (c *Client) BaseChecks(ctx context.Context, sha string) (Checks, error) {
	kept, ignored, err := c.baseChecks(ctx, sha)
	if err != nil {
		return Checks{}, err
	}
	ch := countChecks(kept)
	ch.Ignored = ignored
	return ch, nil
}

// baseChecks reads a base commit's check runs, the newest of each name a
// push or merge queue started or whose event is not known, then its
// statuses; ignored names the runs left out that no kept run shares a
// name with.
func (c *Client) baseChecks(ctx context.Context, sha string) (kept []ciCheck, ignored []string, err error) {
	runs, _, err := c.everyCheckRun(ctx, sha)
	if err != nil {
		return nil, nil, err
	}
	var suites map[int64]suiteRun
	if slices.ContainsFunc(runs, func(r ciCheck) bool { return r.suite != 0 }) {
		suites, err = c.suiteRuns(ctx, sha)
		// A token with no Actions access is shown no workflow runs: every
		// run then counts, as before, rather than the base going
		// unread and every merge into it stalling.
		if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
			return nil, nil, err
		}
	}
	var left []ciCheck
	for _, r := range runs {
		if e, ok := suites[r.suite]; ok && !baseEvents[e.event] {
			left = append(left, r)
			continue
		}
		kept = append(kept, r)
	}
	st, _, err := c.statuses(ctx, sha)
	if err != nil {
		return nil, nil, err
	}
	kept = newestRuns(kept)
	for _, r := range newestRuns(left) {
		if !slices.ContainsFunc(kept, func(k ciCheck) bool { return k.name == r.name }) {
			ignored = append(ignored, r.name)
		}
	}
	return append(kept, st...), ignored, nil
}

// suiteRun is what started a check suite: a workflow, and the event.
type suiteRun struct {
	event    string
	workflow int64
}

// suiteRuns maps each check suite of commit sha's workflow runs to what
// started the run. Only the first 100 runs are read.
func (c *Client) suiteRuns(ctx context.Context, sha string) (map[int64]suiteRun, error) {
	var v struct {
		Runs []struct {
			Event    string `json:"event"`
			Suite    int64  `json:"check_suite_id"`
			Workflow int64  `json:"workflow_id"`
		} `json:"workflow_runs"`
	}
	path := fmt.Sprintf("repos/%s/actions/runs?head_sha=%s&per_page=100", c.repo, sha)
	if _, err := c.getSettled(ctx, path, c.headStamp(sha), &v); err != nil {
		return nil, fmt.Errorf("workflow runs on %s: %w", sha, err)
	}
	out := make(map[int64]suiteRun, len(v.Runs))
	for _, r := range v.Runs {
		out[r.Suite] = suiteRun{event: r.Event, workflow: r.Workflow}
	}
	return out, nil
}
