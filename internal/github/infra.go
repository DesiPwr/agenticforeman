package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// infraMark is a log line that says a job failed for its infrastructure,
// not its code: a 5xx from GitHub or another API, the runner shut down or
// the job cancelled under it, a network timeout, or a scanner that could
// not run (gh can answer "Server Error (HTTP 502)", and
// Sonar says "scan failure, not a quality gate failure").
var infraMark = regexp.MustCompile(`(?i)HTTP[ /][0-9.]*\s*5\d\d\b|\b50[0-4] (Internal Server Error|Bad Gateway|Service Unavailable|Gateway Time-?out)\b|` +
	`runner has received a shutdown signal|The operation was canceled|i/o timeout|TLS handshake timeout|connection timed out|` +
	`Client\.Timeout exceeded|ETIMEDOUT|scan failure, not a quality gate failure`)

// InfraFailure is the first line of a CI log that says the job failed for
// its infrastructure, with Actions' timestamp taken off, or "" when none
// does: rerunning such a job may pass, and no builder can fix it.
func InfraFailure(log string) string {
	for l := range strings.SplitSeq(logStamp.ReplaceAllString(log, ""), "\n") {
		if infraMark.MatchString(l) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// RerunFailed reruns the failed jobs of each workflow run the jobs are in,
// as gh run rerun --failed does: once a run, however many of its jobs are
// named.
func (c *Client) RerunFailed(ctx context.Context, jobIDs []int64) error {
	var runs []int64
	for _, id := range jobIDs {
		run, err := c.jobRun(ctx, id)
		if err != nil {
			return err
		}
		if !slices.Contains(runs, run) {
			runs = append(runs, run)
		}
	}
	for _, run := range runs {
		if _, err := c.api(ctx, "api", "-i", "-X", "POST", fmt.Sprintf("repos/%s/actions/runs/%d/rerun-failed-jobs", c.repo, run)); err != nil {
			return fmt.Errorf("rerun the failed jobs of run %d: %w", run, err)
		}
	}
	return nil
}

// jobRun is the workflow run an Actions job ran in.
func (c *Client) jobRun(ctx context.Context, jobID int64) (int64, error) {
	if jobID == 0 {
		return 0, errors.New("rerun failed jobs: only a GitHub Actions job can be rerun")
	}
	r, err := c.api(ctx, "api", "-i", "-X", "GET", fmt.Sprintf("repos/%s/actions/jobs/%d", c.repo, jobID))
	if err != nil {
		return 0, fmt.Errorf("read job %d: %w", jobID, err)
	}
	var job struct {
		RunID int64 `json:"run_id"`
	}
	if err := json.Unmarshal([]byte(r.body), &job); err != nil || job.RunID == 0 {
		return 0, fmt.Errorf("read job %d: no workflow run in %q", jobID, r.body)
	}
	return job.RunID, nil
}
