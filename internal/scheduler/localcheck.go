package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workflows"
)

// localChecks is what tells a check that runs only locally or by hand from
// one GitHub runs on a pull request, and the ticket's recorded runs that can
// meet one. configured are the repo's [ci] local_only checks, by
// command; workflows its GitHub workflows; runs every result afm recorded of
// the ticket's checks, oldest first.
type localChecks struct {
	configured []string
	workflows  workflows.Set
	runs       []checkrun.Result
}

// isLocal reports whether check runs only locally: the repo names it in
// local_only, or only workflows a pull request does not start run it. A
// check no workflow names, such as another app's, is GitHub's as before.
func (l localChecks) isLocal(check string) bool {
	for _, c := range l.configured {
		if localMatch(check, c) {
			return true
		}
	}
	onPR, known := l.workflows.RunsOnPR(check)
	return known && !onPR
}

// localMatch reports whether a run named name (a run check is named by its
// command, such as "make e2e") is a run of check, given as a command, as
// GitHub shows it ("E2E / e2e") or by job alone: the same text, or the job
// as the command's last word.
func localMatch(check, name string) bool {
	check, name = strings.TrimSpace(check), strings.TrimSpace(name)
	if check == "" || name == "" {
		return false
	}
	if check == name {
		return true
	}
	job := check
	if _, j, ok := strings.Cut(check, " / "); ok {
		job = j
	}
	f := strings.Fields(name)
	return f[len(f)-1] == job
}

// localBroken says why a local-only step does not hold on head, or is
// empty when it does. Only afm's newest recorded run of it counts, and only
// on head, on a clean worktree that did not move while it ran: a builder's
// claim in prose, or a run on an older commit, never does.
func localBroken(step review.CIStep, head string, runs []checkrun.Result) string {
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if !localMatch(step.Check, r.Name) {
			continue
		}
		switch {
		case r.Before == nil || r.After == nil:
			return fmt.Sprintf("the last run of %s afm recorded could not read the commit it ran on", r.Name)
		case r.Before.Head != head:
			return fmt.Sprintf("the last run of %s afm recorded was on commit %s, not %s; run it again with run_check on this commit",
				r.Name, short(r.Before.Head), short(head))
		case !r.Before.Clean() || !r.After.Same(*r.Before):
			return fmt.Sprintf("the last run of %s on %s ran with uncommitted changes, or changed the worktree; commit, then run it again with run_check",
				r.Name, short(head))
		case !r.Passed:
			return fmt.Sprintf("%s failed on %s, as afm recorded it:\n%s", r.Name, short(head), r.Output)
		case step.MaxSeconds > 0 && r.Took > time.Duration(step.MaxSeconds)*time.Second:
			return fmt.Sprintf("%s took %s on %s; the criterion allows %s", r.Name, r.Took, short(head), time.Duration(step.MaxSeconds)*time.Second)
		}
		return ""
	}
	return fmt.Sprintf("%s runs only locally, not on pull requests, and afm has recorded no run of it on %s: run it with run_check, "+
		"which records its result; saying it passed in the pull request is not enough", step.Check, short(head))
}

// withLocalRuns adds to the pull request's summary afm's record of each
// local-only check on head: the repo's local_only checks and those QA's
// steps name. The builder's own words are not the record; this is.
func withLocalRuns(summary string, steps []review.CIStep, local localChecks, head string) string {
	names := slices.Clone(local.configured)
	for _, s := range steps {
		if s.Check == "" || !local.isLocal(s.Check) {
			continue
		}
		if !slices.ContainsFunc(names, func(n string) bool { return localMatch(s.Check, n) }) {
			names = append(names, s.Check)
		}
	}
	if len(names) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## Local-only checks\n\nThese run only locally, never on pull requests. afm's record of each on this commit:\n\n")
	for _, n := range names {
		b.WriteString("- " + localRunLine(n, head, local.runs) + "\n")
	}
	return strings.TrimSpace(b.String())
}

// localRunLine is afm's newest record of check on head, or that it has none.
func localRunLine(check, head string, runs []checkrun.Result) string {
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if !localMatch(check, r.Name) || r.Before == nil || r.Before.Head != head {
			continue
		}
		verdict := map[bool]string{true: "passed", false: "failed"}[r.Passed]
		return fmt.Sprintf("`%s` %s on %s in %s, run by %s through run_check, recorded by afm", r.Command, verdict, short(head), r.Took.Round(time.Second), r.By)
	}
	return fmt.Sprintf("`%s`: no run recorded by afm on %s", check, short(head))
}

// localRuns adds afm's record of the ticket's local-only checks and its
// repeated test runs to the pull request's summary, for the commit it is
// about to push.
func (j *job) localRuns(ctx context.Context, summary string) string {
	head := ""
	if t, err := checkoutput.ReadTree(ctx, j.sb.Dir); err == nil {
		head = t.Head
	}
	local := j.s.localChecksOf(ctx, j.t.Key, j.sb.Dir)
	if len(j.s.cfg.LocalChecks) > 0 || hasCheck(j.ciStep) {
		summary = withLocalRuns(summary, j.ciStep, local, head)
	}
	return withRepeatedRuns(summary, local.runs, head)
}

// CILocalUnrunnableHold is why a ticket is held when a criterion names a
// local-only check that no run check or local_only command runs: no
// builder can make afm's record of it with run_check, so a fix round would
// only loop.
const CILocalUnrunnableHold = "a criterion names a check that runs only locally, and afm has no command to run it with: " +
	"name its command in the repo's [ci] local_only (or the project's CILocalOnly) and resume the ticket"

// unrunnable is the first step naming a local-only check that afm has no
// record of on head and no run check or local_only command to run, if any.
// runnable are the names run_check accepts for the ticket.
func unrunnable(steps []review.CIStep, st github.CIStatus, local localChecks, runnable []string) (review.CIStep, bool) {
	for _, step := range steps {
		if step.Check == "" || reported(step.Check, st) || !local.isLocal(step.Check) {
			continue
		}
		if slices.ContainsFunc(runnable, func(n string) bool { return localMatch(step.Check, n) }) {
			continue
		}
		if localBroken(step, st.HeadSHA, local.runs) != "" {
			return step, true
		}
	}
	return review.CIStep{}, false
}

// runnableChecks are the names run_check accepts for key's checks: its
// lane gate's checks and the run's local_only ones.
func (s *Scheduler) runnableChecks(key string) []string {
	out := slices.Clone(s.cfg.LocalChecks)
	if g, ok := s.lane(key).Gate.(checkLister); ok {
		l := g.CheckList()
		for _, c := range slices.Concat(l.Checks, l.StackChecks) {
			out = append(out, c.Name)
		}
	}
	return out
}

// holdUnrunnable holds a ticket whose criterion names a local-only check no
// builder can run, for a person; its pull request is no longer waited on.
// The inbox and the timeline name the check and the criterion, so the person
// knows which command to name.
func (s *Scheduler) holdUnrunnable(ctx context.Context, l *loop, key string, step review.CIStep) {
	ctx = context.WithoutCancel(ctx)
	w := l.waiting[key]
	delete(l.waiting, key)
	why := fmt.Sprintf("%s (check %q, criterion %q)", CILocalUnrunnableHold, step.Check, step.Criterion)
	s.ciEvent(ctx, key, EventCIHeld, ciBody{PR: w.pr, Head: w.ci.head, Checks: []string{step.Check}, Rules: w.ci.rules, Reason: why})
	s.save(ctx, store.Ticket{Key: key, State: StateHeld, Waits: why, Branch: w.sb.Branch, PR: w.pr, Attempts: max(w.attempt, 1)})
	s.log.Warn("a local-only check no builder can run; held", "ticket", key, "pr", w.pr, "check", step.Check, "criterion", step.Criterion)
}

// hasCheck reports whether any step names a check, so only then are the
// ticket's workflows and runs read.
func hasCheck(steps []review.CIStep) bool {
	for _, s := range steps {
		if s.Check != "" {
			return true
		}
	}
	return false
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// localChecksOf is the ticket's local checks as the CI step reads them: the
// run's local_only checks, the workflows in its worktree and its recorded
// check runs. A part that cannot be read is logged and left out, so a check
// is waited on GitHub as before.
func (s *Scheduler) localChecksOf(ctx context.Context, key, dir string) localChecks {
	l := localChecks{configured: s.cfg.LocalChecks}
	if dir != "" {
		wfs, err := workflows.Read(dir)
		if err != nil {
			s.log.Warn("read the repo's workflows for local-only checks", "ticket", key, "err", err)
		}
		l.workflows = wfs
	}
	evs, err := s.d.Store.ListSubjectEvents(ctx, s.cfg.RunID, key, checkrun.EventFinished)
	if err != nil {
		s.log.Warn("read the ticket's recorded check runs", "ticket", key, "err", err)
		return l
	}
	for _, e := range evs {
		var r checkrun.Result
		if json.Unmarshal([]byte(e.Body), &r) == nil {
			l.runs = append(l.runs, r)
		}
	}
	return l
}

// withRepeatedRuns adds to the pull request's summary afm's record of each
// repeated test run on head: how many times it ran, how many
// passed and which failed first, so a criterion asking for N runs in a row
// is checked from afm's record. A run on another commit is left out.
func withRepeatedRuns(summary string, runs []checkrun.Result, head string) string {
	var lines []string
	for _, r := range runs {
		if r.Repeat > 1 && r.Before != nil && r.Before.Head == head && head != "" {
			lines = append(lines, "- "+repeatedLine(r, head)+"\n")
		}
	}
	if len(lines) == 0 {
		return summary
	}
	return strings.TrimSpace(strings.TrimSpace(summary) + "\n\n## Repeated test runs\n\nafm's record of each test run more than once on this commit, " +
		"through run_check:\n\n" + strings.Join(lines, ""))
}

// repeatedLine is one repeated run of a test as afm recorded it.
func repeatedLine(r checkrun.Result, head string) string {
	line := fmt.Sprintf("`%s` ran %d times on %s: %d of %d passed", r.Command, len(r.Runs), short(head), r.PassedRuns, len(r.Runs))
	first, dirty := 0, 0
	for i, run := range r.Runs {
		if !run.Passed && first == 0 {
			first = i + 1
		}
		if !run.Clean || run.Head != head {
			dirty++
		}
	}
	if first > 0 {
		line += fmt.Sprintf(", run %d failed first", first)
	} else {
		line += ", all in a row"
	}
	if dirty > 0 {
		line += fmt.Sprintf("; %d ran with uncommitted changes", dirty)
	}
	return line + fmt.Sprintf(", run by %s, recorded by afm", r.By)
}
