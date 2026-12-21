package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventBaseRerun records afm re-running a red base's failed jobs by itself,
// and what the re-run did, on the merged ticket. Its body names
// the ticket and says what happened in detail.
const EventBaseRerun = "base_rerun"

// rerunAlreadyFailed begins the question of a red base whose own re-run
// failed again.
const rerunAlreadyFailed = "afm re-ran the failed jobs once by itself, as no failing test's package was changed by the merge, " +
	"and a re-run already failed."

// unrelatedFailure says why rep's failing tests look unrelated to its
// merge, empty when they may be related: every failing test is named with
// its package and none of those packages, nor go.mod, nor a root Go file,
// is among the files the merged pull request changed. A merge whose files
// cannot be read, or that changed none, may be related.
func (b *backend) unrelatedFailure(ctx context.Context, prs pullRequests, rep baseRepair, fails ciFailures) string {
	if len(fails.tests) == 0 {
		return ""
	}
	files, err := prs.ChangedFiles(ctx, rep.PR)
	if err != nil {
		b.cfg.Log.Warn("read the merged pull request's files for a red base", "repo", rep.Repo, "pr", rep.PR, "err", err)
		return ""
	}
	if len(files) == 0 {
		return ""
	}
	var pkgs []string
	for _, t := range fails.tests {
		if t.Package == "" || mergeTouches(t.Package, files) {
			return ""
		}
		if !slices.Contains(pkgs, t.Package) {
			pkgs = append(pkgs, t.Package)
		}
	}
	return fmt.Sprintf("%s failed in %s, which %s #%d did not change", failingNames(fails), strings.Join(pkgs, ", "), rep.Ticket, rep.PR)
}

func failingNames(fails ciFailures) string {
	names := make([]string, len(fails.tests))
	for i, t := range fails.tests {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

// mergeTouches reports whether a merge changing files may have changed Go
// package pkg: a file in its directory or its testdata, the module's
// go.mod or go.sum, or a Go file at the repo's root, which afm cannot tell
// apart from pkg.
func mergeTouches(pkg string, files []string) bool {
	for _, f := range files {
		f = strings.TrimPrefix(f, "./")
		if before, _, ok := strings.Cut(f, "/testdata/"); ok {
			f = before + "/x"
		}
		dir := path.Dir(f)
		switch {
		case f == "go.mod" || f == "go.sum":
			return true
		case dir == ".":
			if strings.HasSuffix(f, ".go") {
				return true
			}
		case pkg == dir || strings.HasSuffix(pkg, "/"+dir):
			return true
		}
	}
	return false
}

// rerunByItself re-runs rep's failed jobs once, with no decision, when its
// failure looks unrelated to the merge, and records it. It reports whether
// it did.
func (b *backend) rerunByItself(ctx context.Context, prs pullRequests, rep baseRepair, logs []github.FailedCheck) (bool, error) {
	why := b.unrelatedFailure(ctx, prs, rep, readFailures(logs))
	jobs := rerunJobs(logs)
	rr, ok := prs.(jobRerunner)
	if why == "" || len(jobs) == 0 || !ok {
		return false, nil
	}
	for _, j := range jobs {
		if err := rr.Rerun(ctx, j); err != nil {
			b.cfg.Log.Warn("re-run a red base's failed job; a person decides it", "repo", rep.Repo, "job", j, "err", err)
			return false, nil
		}
	}
	rep.AutoRerun, rep.Jobs = why, jobs
	rep.Outcome = "afm re-ran the failed jobs once by itself"
	b.cfg.Log.Info("re-ran a red base's unrelated failure once", "repo", rep.Repo, "base", rep.Base, "why", why)
	if err := b.rerunEvent(ctx, rep, fmt.Sprintf("%s is red after afm merged %s, but %s, so afm re-ran the failed jobs once before asking anyone.",
		rep.Base, rep.Merge, why)); err != nil {
		return true, err
	}
	return true, b.record(ctx, rep)
}

// afterRerun settles a repair afm re-ran by itself, its base still red:
// once the re-run's own result is in, a failure again raises the decision.
// A result still pending, or GitHub still showing the jobs afm re-ran, is
// waited for.
func (b *backend) afterRerun(ctx context.Context, prs pullRequests, base merge.Base, rep baseRepair) error {
	if !base.Checks.Completed() {
		return nil
	}
	var logs []github.FailedCheck
	if r, ok := prs.(failedLogReader); ok {
		got, err := r.FailedLogs(ctx, base.Tip)
		if err != nil {
			return fmt.Errorf("read the re-run's failed logs: %w", err)
		}
		logs = got
	}
	if slices.ContainsFunc(logs, func(f github.FailedCheck) bool { return slices.Contains(rep.Jobs, f.JobID) }) {
		return nil
	}
	rep.Failing = base.Checks.Failed()
	diag, problem := b.diagnose(ctx, rep, logs)
	d := repairDecision(&rep, diag, problem, logs, flakiness{})
	d.Question = rerunAlreadyFailed + "\n" + d.Question
	filed, err := fileRepair(ctx, b, d)
	if err != nil {
		return err
	}
	rep.DecisionID, rep.Outcome = filed, ""
	if err := b.rerunEvent(ctx, rep, fmt.Sprintf("afm's re-run of %s failed again, so it asked a person (decision %d).", rep.Base, filed)); err != nil {
		return err
	}
	return b.record(ctx, rep)
}

// rerunEvent records on the merged ticket what afm's own re-run did.
func (b *backend) rerunEvent(ctx context.Context, rep baseRepair, detail string) error {
	body, err := json.Marshal(map[string]string{"ticket": rep.Ticket, "base": rep.Base, "detail": detail})
	if err != nil {
		return fmt.Errorf("record afm's re-run of %s: %w", rep.Base, err)
	}
	return b.event(ctx, rep.RunID, EventBaseRerun, rep.Ticket, string(body))
}

// fileRepair files a red base's decision and returns its id.
func fileRepair(ctx context.Context, b *backend, d store.PersonDecision) (int64, error) {
	filed, err := decision.File(ctx, b.st, d)
	if err != nil {
		return 0, fmt.Errorf("put the red base to a person: %w", err)
	}
	return filed.ID, nil
}

// sameRepair reports whether two records are of one repair: the same
// decision, or, while one has none yet as afm re-runs it by itself, the
// same red tip.
func sameRepair(a, b baseRepair) bool {
	if a.DecisionID != 0 && b.DecisionID != 0 {
		return a.DecisionID == b.DecisionID
	}
	return strings.EqualFold(a.Repo, b.Repo) && a.Base == b.Base && a.Tip == b.Tip
}
