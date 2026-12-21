package github

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// CIStatus is where a pull request's checks stand on its head commit. Every
// check reported counts, required by the base branch's rules or not, unless
// it is ignored. Reported counts the checks seen at all; one required by
// the rules but not reported yet is Pending. Checks are each check with its
// result, ignored ones too, so a verdict can say what it was made from.
// Changed, the files the pull request changes, is read only once every
// check completed and one failed, as only then is it needed.
// RulesUnreadable is GitHub's reason when it refused to show the base
// branch's rules, as it does for a private repository on the free plan; no
// check is then waited for before it reports.
type CIStatus struct {
	HeadSHA         string
	Reported        int
	Pending         []string
	Failed          []FailedCheck
	Checks          []CheckResult
	Changed         []string
	RulesUnreadable string
}

// The results a CheckResult may have. A required check not reported yet is
// pending.
const (
	ResultPassed  = "passed"
	ResultFailed  = "failed"
	ResultPending = "pending"
)

// CheckResult is one check on the head and its result. Ignored says the
// pack or project lists it, so it does not count toward the verdict.
// Started and Completed are when a check run ran, zero for a commit status;
// Completed is zero, too, while it runs.
type CheckResult struct {
	Name      string
	Result    string
	Ignored   bool
	Started   time.Time
	Completed time.Time
}

// FailedCheck is a completed counted check that did not pass. JobID is
// its GitHub Actions job, which can be rerun and has a log; it is 0 for a
// check another CI reports, and Log is then empty. Started and Completed
// are when a check run ran, zero for a commit status, which says neither.
// Related are the other jobs that failed in the same workflow run on the
// same head and are not failed checks themselves: a required summary job's
// own log often says only that one of them failed.
type FailedCheck struct {
	Name  string
	JobID int64
	Log   string // what of the job's log a fix prompt quotes: its failed step
	// Full is the job's whole log, numbered as LogLines numbers it, kept for
	// the builder to read more of with the hub's ci_log tool.
	Full      string `json:"-"`
	Started   time.Time
	Completed time.Time
	Related   []JobLog
	// Cancelled says the run was cancelled and no newer run of the check
	// followed: it did not finish, so it says nothing about the code.
	Cancelled bool
	// App is the slug of the app that made the check run, such as
	// github-actions; empty for a commit status.
	App string
}

// JobLog is a failed GitHub Actions job, what of its log a prompt quotes,
// and its whole log, kept for ci_log.
type JobLog struct {
	Name  string
	JobID int64
	Log   string
	Full  string `json:"-"`
}

// The end of a log a builder is shown: enough for a test failure and its
// summary, not the whole run. relatedBytes bounds the related jobs' logs of
// one failed check in total, however many shards failed.
const (
	logLines     = 40
	logBytes     = 4000
	relatedBytes = 8000
)

// ciCheck is one check run or commit status, as CIStatus needs it. suite is
// an Actions job's check suite, one for each workflow run. id is a check
// run's own, whatever app made it; cancelled is a failed run that was
// cancelled rather than finished.
type ciCheck struct {
	name      string
	id        int64
	jobID     int64
	suite     int64
	pending   bool
	failed    bool
	cancelled bool
	app       string // the slug of the app that made a check run
	// started and completed are a check run's; a status has neither.
	started, completed time.Time
}

// CIStatus reads where pull request number's checks stand on its head
// commit. A check named in ignore, as GitHub shows it ("workflow / job") or
// by job alone, does not count.
func (c *Client) CIStatus(ctx context.Context, number int, ignore []string) (CIStatus, error) {
	p, _, err := c.pull(ctx, number)
	if err != nil {
		return CIStatus{}, err
	}
	required, unreadable, err := c.requiredChecks(ctx, p.BaseRef)
	if err != nil {
		return CIStatus{}, err
	}
	checks, _, err := c.allChecks(ctx, p.HeadSHA)
	if err != nil {
		return CIStatus{}, err
	}
	st := tally(p.HeadSHA, required, ignore, checks)
	st.RulesUnreadable = unreadable
	if len(st.Failed) == 0 || len(st.Pending) > 0 {
		return st, nil
	}
	for i, f := range st.Failed {
		if f.JobID != 0 {
			st.Failed[i].Log, st.Failed[i].Full = c.readStep(ctx, f.JobID, logBytes)
		}
	}
	c.addRelated(ctx, st.Failed, checks, c.readStep)
	if st.Changed, err = c.changedFiles(ctx, number); err != nil {
		return CIStatus{}, err
	}
	return st, nil
}

// tally sorts the checks that are not ignored into pending and failed, and
// lists every check with its result. Every check counts, not only those the
// rules require: a failing one the rules do not require is still a failure
// nobody would otherwise be told of. A required check not
// reported yet is pending.
func tally(head string, required, ignore []string, checks []ciCheck) CIStatus {
	st := CIStatus{HeadSHA: head}
	seen := map[string]bool{}
	for _, ch := range checks {
		seen[ch.name] = true
		r := CheckResult{Name: ch.name, Result: ResultPassed, Ignored: CheckListed(ch.name, ignore), Started: ch.started, Completed: ch.completed}
		switch {
		case ch.pending:
			r.Result = ResultPending
		case ch.failed:
			r.Result = ResultFailed
		}
		st.Checks = append(st.Checks, r)
		if r.Ignored {
			continue
		}
		st.Reported++
		switch r.Result {
		case ResultPending:
			st.Pending = append(st.Pending, ch.name)
		case ResultFailed:
			st.Failed = append(st.Failed, FailedCheck{Name: ch.name, JobID: ch.jobID, Started: ch.started, Completed: ch.completed, Cancelled: ch.cancelled, App: ch.app})
		}
	}
	for _, name := range required {
		if seen[name] {
			continue
		}
		r := CheckResult{Name: name, Result: ResultPending, Ignored: CheckListed(name, ignore)}
		st.Checks = append(st.Checks, r)
		if !r.Ignored {
			st.Pending = append(st.Pending, name)
		}
	}
	return st
}

// CheckListed reports whether a check is in list. GitHub names a check run
// by its job alone, so "workflow / job", as GitHub's pages show it, matches
// a check named job too.
func CheckListed(name string, list []string) bool {
	for _, l := range list {
		if l == name || strings.HasSuffix(l, " / "+name) {
			return true
		}
	}
	return false
}

// requiredChecks reads the checks the branch's rulesets require. Branch
// protection's own list needs admin rights to read, so it is not consulted.
// A repository with no rules, or none GitHub shows afm, requires none. A 403
// says the rules cannot be read (a private repository on the free plan):
// unreadable is then the reason, and none are required either, so only
// the checks reported count rather than CI going unhandled.
func (c *Client) requiredChecks(ctx context.Context, branch string) (checks []string, unreadable string, err error) {
	var rules []struct {
		Type       string `json:"type"`
		Parameters struct {
			Checks []struct {
				Context string `json:"context"`
			} `json:"required_status_checks"`
		} `json:"parameters"`
	}
	_, err = c.getSettled(ctx, fmt.Sprintf("repos/%s/rules/branches/%s", c.repo, branch), rulesStamp, &rules)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, "", nil
	case errors.Is(err, ErrForbidden):
		return nil, err.Error(), nil
	case err != nil:
		return nil, "", fmt.Errorf("rules of branch %s: %w", branch, err)
	}
	for _, r := range rules {
		if r.Type != "required_status_checks" {
			continue
		}
		for _, ch := range r.Parameters.Checks {
			if !slices.Contains(checks, ch.Context) {
				checks = append(checks, ch.Context)
			}
		}
	}
	return checks, "", nil
}

// maxFilePages bounds changedFiles: GitHub lists at most 3,000 files.
const maxFilePages = 30

// changedFiles lists the files a pull request changes, a page at a time.
func (c *Client) changedFiles(ctx context.Context, number int) ([]string, error) {
	var out []string
	for page := 1; page <= maxFilePages; page++ {
		var v []struct {
			Filename string `json:"filename"`
		}
		path := fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100&page=%d", c.repo, number, page)
		if _, err := c.getSettled(ctx, path, c.stampOf(number), &v); err != nil {
			return nil, fmt.Errorf("files of pull request %d: %w", number, err)
		}
		for _, f := range v {
			out = append(out, f.Filename)
		}
		if len(v) < 100 {
			break
		}
	}
	return out, nil
}

// addRelated gives each failed check the other failed Actions jobs of its
// workflow run. A job that is itself a failed check already has its log,
// and one that is not goes under the first failed check of its run only,
// so each log is read and sent once. The related logs share relatedBytes
// between them, so many failed jobs cannot swamp the prompt. read is what
// of a job's log is quoted, at most so many bytes, and what is kept whole.
func (c *Client) addRelated(ctx context.Context, failed []FailedCheck, checks []ciCheck, read func(context.Context, int64, int) (string, string)) {
	suites := map[int64]int64{} // job to its check suite
	for _, ch := range checks {
		suites[ch.jobID] = ch.suite
	}
	taken := map[int64]bool{}
	for _, f := range failed {
		taken[f.JobID] = true
	}
	owner := map[int64]int{} // a related job to the index of its failed check
	var jobs []ciCheck
	for i, f := range failed {
		suite := suites[f.JobID]
		for _, ch := range checks {
			if f.JobID == 0 || suite == 0 || ch.suite != suite || !ch.failed || ch.jobID == 0 || taken[ch.jobID] {
				continue
			}
			taken[ch.jobID] = true
			owner[ch.jobID] = i
			jobs = append(jobs, ch)
		}
	}
	if len(jobs) == 0 {
		return
	}
	share := min(logBytes, relatedBytes/len(jobs))
	for _, j := range jobs {
		i := owner[j.jobID]
		quoted, kept := read(ctx, j.jobID, share)
		failed[i].Related = append(failed[i].Related, JobLog{Name: j.name, JobID: j.jobID, Log: quoted, Full: kept})
	}
}

// JobLog reads what of an Actions job's log a fix prompt quotes, its failed
// step, as CIStatus gives a failed check's, for a job whose log CIStatus did
// not read: a review acted on before the rest of its run finished.
func (c *Client) JobLog(ctx context.Context, jobID int64) string {
	quoted, _ := c.readStep(ctx, jobID, logBytes)
	return quoted
}

// logStamp is the time Actions puts at the start of every log line.
var logStamp = regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT[\d:.]+Z ?`)

func tail(log string, size int) string {
	lines := strings.Split(strings.TrimRight(logStamp.ReplaceAllString(log, ""), "\n"), "\n")
	lines = lines[max(0, len(lines)-logLines):]
	out := strings.Join(lines, "\n")
	if len(out) > size {
		out = out[len(out)-size:]
	}
	return out
}

// Rerun starts a failed GitHub Actions job again on the same commit.
func (c *Client) Rerun(ctx context.Context, jobID int64) error {
	if jobID == 0 {
		return errors.New("rerun: only a GitHub Actions job can be rerun")
	}
	if _, err := c.api(ctx, "api", "-i", "-X", "POST", fmt.Sprintf("repos/%s/actions/jobs/%d/rerun", c.repo, jobID)); err != nil {
		return fmt.Errorf("rerun job %d: %w", jobID, err)
	}
	return nil
}
