package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Pull is a pull request as the REST API reports it. MergeCommit is set
// once merged. MergeState is GitHub's mergeable_state: clean, unstable or
// has_hooks when it may merge, else dirty (conflicts), behind (its base
// moved and the branch rules want it up to date), blocked (the branch
// rules hold it), draft, or unknown while GitHub works it out.
type Pull struct {
	Number      int
	State       State
	HeadSHA     string
	BaseRef     string // the branch it merges into
	URL         string
	MergeCommit string
	Title       string
	MergeState  string
	Author      string // the login that opened it, who cannot be asked to review it
	Draft       bool   // a draft, which GitHub asks no one to review
	Body        string // its description
}

// The mergeable states GitHub lets a pull request merge in.
var mergeableStates = map[string]bool{"clean": true, "unstable": true, "has_hooks": true}

// Mergeable says whether GitHub reports the pull request may merge.
func (p Pull) Mergeable() bool { return mergeableStates[p.MergeState] }

// Approval is where a pull request's reviews stand, counting each
// reviewer's latest approving, change-requesting or dismissed review.
type Approval struct {
	Approvers        []string
	ChangesRequested []string
	// Dismissed are those whose latest verdict was dismissed, as a push to
	// a repo that dismisses stale reviews does to an approval.
	Dismissed []string
}

// Approved reports whether someone approved and nobody still asks for
// changes.
func (a Approval) Approved() bool { return len(a.Approvers) > 0 && len(a.ChangesRequested) == 0 }

// Checks are the check runs and commit statuses on one commit. A status is
// counted like a check run, named by its context. Cancelled are those of
// Failing whose run was cancelled rather than finished: a pull request's
// own are re-run, but on a base branch they say nothing about its code
// .
type Checks struct {
	Total int
	// Names are every check read, so who counts them can say which.
	Names     []string
	Pending   int
	Failing   []string // names of completed runs that did not pass
	Cancelled []string
	// Ignored are the runs BaseChecks left out of a base commit's CI, as
	// no push or merge queue started them, each name once.
	Ignored []string
}

// Failed are the names of completed runs that did not pass and were not
// cancelled: a failure, a time-out or an error.
func (c Checks) Failed() []string {
	var out []string
	for _, n := range c.Failing {
		if !slices.Contains(c.Cancelled, n) {
			out = append(out, n)
		}
	}
	return out
}

// Completed reports whether at least one check ran and none is still going.
func (c Checks) Completed() bool { return c.Total > 0 && c.Pending == 0 }

// Passed reports whether every check completed and passed.
func (c Checks) Passed() bool { return c.Completed() && len(c.Failing) == 0 }

// Pull reads a pull request, or returns an error wrapping ErrNotFound.
func (c *Client) Pull(ctx context.Context, number int) (Pull, error) {
	p, _, err := c.pull(ctx, number)
	return p, err
}

func (c *Client) pull(ctx context.Context, number int) (Pull, bool, error) {
	var v struct {
		Number      int    `json:"number"`
		State       string `json:"state"`
		Merged      bool   `json:"merged"`
		Draft       bool   `json:"draft"`
		HTMLURL     string `json:"html_url"`
		MergeCommit string `json:"merge_commit_sha"`
		Title       string `json:"title"`
		Body        string `json:"body"`
		MergeState  string `json:"mergeable_state"`
		UpdatedAt   string `json:"updated_at"`
		User        struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	changed, err := c.getJSON(ctx, fmt.Sprintf("repos/%s/pulls/%d", c.repo, number), &v)
	if err != nil {
		return Pull{}, false, fmt.Errorf("pull request %d: %w", number, err)
	}
	c.setStamp(number, stamp{head: v.Head.SHA, updated: v.UpdatedAt})
	p := Pull{Number: v.Number, State: Open, HeadSHA: v.Head.SHA, BaseRef: v.Base.Ref, URL: v.HTMLURL, Title: v.Title, MergeState: v.MergeState,
		Author: v.User.Login, Draft: v.Draft, Body: v.Body}
	switch {
	case v.Merged:
		// merge_commit_sha is a test merge while open, so read it only now.
		p.State, p.MergeCommit = Merged, v.MergeCommit
	case v.State == "closed":
		p.State = Closed
	}
	return p, changed, nil
}

// Reviews reads a pull request's reviews. Only the first 100 are read; a
// pull request afm opens has far fewer.
func (c *Client) Reviews(ctx context.Context, number int) (Approval, error) {
	a, _, err := c.reviews(ctx, number)
	return a, err
}

func (c *Client) reviews(ctx context.Context, number int) (Approval, bool, error) {
	var v []struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		State string `json:"state"`
	}
	path := fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", c.repo, number)
	changed, err := c.getSettled(ctx, path, c.stampOf(number), &v)
	if err != nil {
		return Approval{}, false, fmt.Errorf("reviews of pull request %d: %w", number, err)
	}
	// Reviews come oldest first. A comment leaves a reviewer's verdict as
	// it was; a dismissal clears it.
	latest := map[string]string{}
	var order []string
	for _, r := range v {
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			if _, seen := latest[r.User.Login]; !seen {
				order = append(order, r.User.Login)
			}
			latest[r.User.Login] = r.State
		}
	}
	var a Approval
	for _, who := range order {
		switch latest[who] {
		case "APPROVED":
			a.Approvers = append(a.Approvers, who)
		case "CHANGES_REQUESTED":
			a.ChangesRequested = append(a.ChangesRequested, who)
		case "DISMISSED":
			a.Dismissed = append(a.Dismissed, who)
		}
	}
	return a, changed, nil
}

// Checks reads the check runs and commit statuses on a commit.
func (c *Client) Checks(ctx context.Context, sha string) (Checks, error) {
	ch, _, err := c.checks(ctx, sha)
	return ch, err
}

// checks reads both kinds of check. CI that reports through the older
// statuses API (Jenkins, many hosted services) makes no check runs, so a
// failing status must count too.
func (c *Client) checks(ctx context.Context, sha string) (Checks, bool, error) {
	all, changed, err := c.allChecks(ctx, sha)
	if err != nil {
		return Checks{}, false, err
	}
	return countChecks(all), changed, nil
}

// countChecks counts checks into where they stand.
func countChecks(all []ciCheck) Checks {
	ch := Checks{Total: len(all)}
	for _, x := range all {
		ch.Names = append(ch.Names, x.name)
		switch {
		case x.pending:
			ch.Pending++
		case x.failed:
			ch.Failing = append(ch.Failing, x.name)
			if x.cancelled {
				ch.Cancelled = append(ch.Cancelled, x.name)
			}
		}
	}
	return ch
}

// allChecks reads a commit's check runs, then its statuses.
func (c *Client) allChecks(ctx context.Context, sha string) ([]ciCheck, bool, error) {
	runs, runsChanged, err := c.checkRuns(ctx, sha)
	if err != nil {
		return nil, false, err
	}
	st, statusChanged, err := c.statuses(ctx, sha)
	if err != nil {
		return nil, false, err
	}
	return append(runs, st...), runsChanged || statusChanged, nil
}

// checkPageSize is how many checks GitHub lists to a page, and
// maxCheckPages bounds the pages of them one commit is read to.
const (
	checkPageSize = 100
	maxCheckPages = 30
)

// everyPage reads every page of one of a commit's check lists: add takes a
// page into the list and returns how many it held. A check left unread
// could be a failure, so more pages than the bound is an error rather than
// a shorter list.
func everyPage[T any](ctx context.Context, c *Client, sha, path string, add func(T) int) (changed bool, err error) {
	for n := 1; n <= maxCheckPages; n++ {
		at := path
		if n > 1 {
			at = fmt.Sprintf("%s&page=%d", path, n)
		}
		var v T
		moved, err := c.getSettled(ctx, at, c.headStamp(sha), &v)
		if err != nil {
			return false, err
		}
		changed = changed || moved
		if add(v) < checkPageSize {
			return changed, nil
		}
	}
	return false, fmt.Errorf("more than %d on one commit", maxCheckPages*checkPageSize)
}

// statusPage is a page of GitHub's combined status of a commit.
type statusPage struct {
	Statuses []struct {
		Context string `json:"context"`
		State   string `json:"state"`
	} `json:"statuses"`
}

// statuses reads a commit's statuses, the latest for each context.
func (c *Client) statuses(ctx context.Context, sha string) ([]ciCheck, bool, error) {
	var out []ciCheck
	path := fmt.Sprintf("repos/%s/commits/%s/status?per_page=%d", c.repo, sha, checkPageSize)
	changed, err := everyPage(ctx, c, sha, path, func(v statusPage) int {
		for _, s := range v.Statuses {
			// Anything but success or pending is failure or error.
			out = append(out, ciCheck{name: s.Context, pending: s.State == "pending", failed: s.State != "success" && s.State != "pending"})
		}
		return len(v.Statuses)
	})
	if err != nil {
		return nil, false, fmt.Errorf("statuses on %s: %w", sha, err)
	}
	return out, changed, nil
}

// checkRuns reads a commit's check runs, one of each name: see headRuns.
func (c *Client) checkRuns(ctx context.Context, sha string) ([]ciCheck, bool, error) {
	runs, changed, err := c.everyCheckRun(ctx, sha)
	if err != nil {
		return nil, false, err
	}
	out, err := c.headRuns(ctx, sha, runs)
	if err != nil {
		return nil, false, err
	}
	return out, changed, nil
}

// checkRunPage is a page of a commit's check runs.
type checkRunPage struct {
	CheckRuns []struct {
		ID         int64     `json:"id"`
		Name       string    `json:"name"`
		Status     string    `json:"status"`
		Conclusion string    `json:"conclusion"`
		Started    time.Time `json:"started_at"`
		Completed  time.Time `json:"completed_at"`
		App        struct {
			Slug string `json:"slug"`
		} `json:"app"`
		Suite struct {
			ID int64 `json:"id"`
		} `json:"check_suite"`
	} `json:"check_runs"`
}

// everyCheckRun reads a commit's check runs, every run of each name. A run
// GitHub Actions made has its job's id, which is the check run's own.
func (c *Client) everyCheckRun(ctx context.Context, sha string) ([]ciCheck, bool, error) {
	var out []ciCheck
	path := fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=%d", c.repo, sha, checkPageSize)
	changed, err := everyPage(ctx, c, sha, path, func(v checkRunPage) int {
		for _, r := range v.CheckRuns {
			x := ciCheck{name: r.Name, pending: r.Status != "completed", started: r.Started, completed: r.Completed, id: r.ID, app: r.App.Slug}
			x.failed = !x.pending && r.Conclusion != "success" && r.Conclusion != "neutral" && r.Conclusion != "skipped"
			x.cancelled = x.failed && r.Conclusion == "cancelled"
			if r.App.Slug == "github-actions" {
				x.jobID, x.suite = r.ID, r.Suite.ID
			}
			out = append(out, x)
		}
		return len(v.CheckRuns)
	})
	if err != nil {
		return nil, false, fmt.Errorf("checks on %s: %w", sha, err)
	}
	return out, changed, nil
}

// headRuns is one run of each check name on commit sha: the newest, unless
// a job of that name in another workflow, or started by another event,
// stands worse, as a newer pass says nothing about its failure. When GitHub
// will not show the workflow runs, the newest of the name stands.
func (c *Client) headRuns(ctx context.Context, sha string, runs []ciCheck) ([]ciCheck, error) {
	newest := newestRuns(runs)
	stands := map[string]int{}
	for _, r := range newest {
		stands[r.name] = severity(r)
	}
	// The workflow runs are read only when a run left out could matter.
	if !slices.ContainsFunc(runs, func(r ciCheck) bool { return r.suite != 0 && severity(r) > stands[r.name] }) {
		return newest, nil
	}
	suites, err := c.suiteRuns(ctx, sha)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return newest, nil
	}
	if err != nil {
		return nil, err
	}
	return worstOfEachName(runs, suites), nil
}

// severity ranks what a run says of its check, the worst highest.
func severity(r ciCheck) int {
	switch {
	case r.failed && !r.cancelled:
		return 3
	case r.pending:
		return 2
	case r.cancelled:
		return 1
	}
	return 0
}

// worstOfEachName takes the newest run of each name in each app, workflow
// and event, and of those the worst standing one of each name.
func worstOfEachName(runs []ciCheck, suites map[int64]suiteRun) []ciCheck {
	type source struct {
		app string
		run suiteRun
	}
	var sources []source
	of := map[source][]ciCheck{}
	for _, r := range runs {
		k := source{app: r.app, run: suites[r.suite]}
		if _, seen := of[k]; !seen {
			sources = append(sources, k)
		}
		of[k] = append(of[k], r)
	}
	at := map[string]int{}
	var out []ciCheck
	for _, k := range sources {
		for _, r := range newestRuns(of[k]) {
			i, seen := at[r.name]
			switch {
			case !seen:
				at[r.name] = len(out)
				out = append(out, r)
			case severity(r) > severity(out[i]):
				out[i] = r
			}
		}
	}
	return out
}

// newestRuns keeps each check's newest run, in the order the names first
// appear. A check runs again on the same head when its workflow is
// triggered again (a retitle, a rerun), and the older run, failed or
// cancelled as superseded, says nothing about the head any more.
func newestRuns(runs []ciCheck) []ciCheck {
	at := map[string]int{}
	var out []ciCheck
	for _, r := range runs {
		i, seen := at[r.name]
		switch {
		case !seen:
			at[r.name] = len(out)
			out = append(out, r)
		case newer(r, out[i]):
			out[i] = r
		}
	}
	return out
}

// newer reports whether run a began after run b: by start, then by
// completion, then by id, which GitHub hands out in order.
func newer(a, b ciCheck) bool {
	switch {
	case !a.started.Equal(b.started):
		return a.started.After(b.started)
	case !a.completed.Equal(b.completed):
		return a.completed.After(b.completed)
	}
	return a.id > b.id
}

// Merge methods afm may use. GitHub's third, rebase, rewrites the branch's
// commits, so it is refused.
const (
	MethodSquash = "squash"
	MethodMerge  = "merge"
)

// MergeMethods are the merge methods a repository allows. GitHub reports
// them only to those who may push; when it does not, each reads allowed and
// GitHub's own refusal says otherwise at merge time.
type MergeMethods struct {
	Squash bool
	Merge  bool
	Rebase bool
}

// Preferred is the method afm merges with in the repository: a squash where
// allowed, else a merge commit; empty when only rebasing is, which afm
// never does.
func (m MergeMethods) Preferred() string {
	switch {
	case m.Squash:
		return MethodSquash
	case m.Merge:
		return MethodMerge
	}
	return ""
}

// MergeMethods reads the merge methods the repository allows.
func (c *Client) MergeMethods(ctx context.Context) (MergeMethods, error) {
	var v struct {
		Squash *bool `json:"allow_squash_merge"`
		Merge  *bool `json:"allow_merge_commit"`
		Rebase *bool `json:"allow_rebase_merge"`
	}
	if _, err := c.getJSON(ctx, "repos/"+c.repo, &v); err != nil {
		return MergeMethods{}, fmt.Errorf("merge methods of %s: %w", c.repo, err)
	}
	allowed := func(b *bool) bool { return b == nil || *b }
	return MergeMethods{Squash: allowed(v.Squash), Merge: allowed(v.Merge), Rebase: allowed(v.Rebase)}, nil
}

// Merge merges a pull request with method, only if its head is still sha
// (the commit whose approval and checks were just read), and returns the
// merge commit. A subject, when given, is the merge commit's title, so a
// squash follows the repo's commit conventions. It never rebases.
func (c *Client) Merge(ctx context.Context, number int, method, sha, subject string) (string, error) {
	switch {
	case method == "rebase":
		return "", fmt.Errorf("merge pull request %d by rebase: %w", number, ErrHistoryRewrite)
	case method != MethodSquash && method != MethodMerge:
		return "", fmt.Errorf("merge pull request %d: method %q is not squash or merge", number, method)
	case sha == "":
		return "", fmt.Errorf("merge pull request %d: the head commit that was checked is required", number)
	}
	path := fmt.Sprintf("repos/%s/pulls/%d/merge", c.repo, number)
	args := []string{"api", "-i", "-X", "PUT", "-f", "merge_method=" + method, "-f", "sha=" + sha}
	if subject != "" {
		args = append(args, "-f", "commit_title="+subject)
	}
	r, err := c.api(ctx, append(args, path)...)
	// GitHub answers 405 when the pull request cannot be merged and 409 when
	// its head is no longer sha: refusals about the pull request, not faults.
	if err != nil && (r.status == 405 || r.status == 409) {
		return "", fmt.Errorf("merge pull request %d: %w: %w", number, ErrMergeRefused, err)
	}
	if err != nil {
		return "", fmt.Errorf("merge pull request %d: %w", number, err)
	}
	var v struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	if err := json.Unmarshal([]byte(r.body), &v); err != nil {
		return "", fmt.Errorf("merge pull request %d: decode: %w", number, err)
	}
	if !v.Merged {
		return "", fmt.Errorf("merge pull request %d: %w: %s", number, ErrMergeRefused, message(r.body))
	}
	return v.SHA, nil
}
