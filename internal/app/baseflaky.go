package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/github"
)

// failedTest is a test a red base's CI failed, and its package when the log
// names it.
type failedTest struct{ Name, Package string }

// ciFailures are the tests a red base's logs show failing; timeout says
// every one of them failed by timing out.
type ciFailures struct {
	tests   []failedTest
	timeout bool
}

// The Go test output readFailures reads: a test or subtest failing, a
// package failing, go test's own timeout and the tests it was running, and
// a message saying something timed out.
var (
	failLine     = regexp.MustCompile(`^\s*--- FAIL: (\S+)`)
	failPkgLine  = regexp.MustCompile(`^FAIL\s+(\S+)`)
	timeoutPanic = regexp.MustCompile(`^panic: test timed out`)
	runningLine  = regexp.MustCompile(`^\s+(Test[^/\s]*)\S* \(`)
	timedOut     = regexp.MustCompile(`(?i)timed out|deadline exceeded|timeout`)
)

// readFailures reads the failing tests out of a red base's logs. A subtest
// counts as its top-level test, which a person or afm can run.
func readFailures(logs []github.FailedCheck) ciFailures {
	var r failureReader
	for _, f := range logs {
		r.read(f.Log)
		for _, rel := range f.Related {
			r.read(rel.Log)
		}
	}
	out := ciFailures{timeout: len(r.all) > 0}
	for _, e := range r.all {
		out.tests = append(out.tests, failedTest{Name: e.name, Package: e.pkg})
		out.timeout = out.timeout && e.timeout
	}
	return out
}

type failingTest struct {
	name, pkg string
	timeout   bool
}

// failureReader reads failing tests from logs, one line at a time.
type failureReader struct {
	all     []*failingTest
	pending []*failingTest // failed, their package not yet named
	cur     *failingTest   // whose messages these lines are
	panic   bool           // reading the tests go test's timeout names
}

func (r *failureReader) read(log string) {
	for _, l := range github.FailureLines(log) {
		r.line(l)
	}
	r.pending, r.cur, r.panic = nil, nil, false
}

func (r *failureReader) line(l string) {
	if m := failLine.FindStringSubmatch(l); m != nil {
		r.cur, r.panic = r.test(strings.SplitN(m[1], "/", 2)[0]), false
		return
	}
	if m := failPkgLine.FindStringSubmatch(l); m != nil {
		for _, e := range r.pending {
			e.pkg = m[1]
		}
		r.pending, r.cur, r.panic = nil, nil, false
		return
	}
	if timeoutPanic.MatchString(l) {
		r.cur, r.panic = nil, true
		return
	}
	if m := runningLine.FindStringSubmatch(l); r.panic && m != nil {
		r.test(m[1]).timeout = true
		return
	}
	if r.cur != nil && timedOut.MatchString(l) {
		r.cur.timeout = true
	}
}

// test is the failing test name awaiting its package, added if new.
func (r *failureReader) test(name string) *failingTest {
	if i := slices.IndexFunc(r.pending, func(e *failingTest) bool { return e.name == name }); i >= 0 {
		return r.pending[i]
	}
	e := &failingTest{name: name}
	r.all = append(r.all, e)
	r.pending = append(r.pending, e)
	return e
}

// flakiness is why a red base looks flaky, and its failing tests; why is
// empty when it does not.
type flakiness struct {
	why   string
	tests []failedTest
}

func (f flakiness) names() string {
	names := make([]string, len(f.tests))
	for i, t := range f.tests {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}

// flakiness says whether rep's failure looks flaky: every failing test
// timed out on CI, or each passes when afm runs it on the red tip itself.
// A timeout needs no local run.
func (b *backend) flakiness(ctx context.Context, rep baseRepair, fails ciFailures) flakiness {
	f := flakiness{tests: fails.tests}
	if len(f.tests) == 0 {
		return flakiness{}
	}
	if fails.timeout {
		f.why = f.names() + " timed out on CI"
		return f
	}
	if !b.passLocally(ctx, rep, f.tests) {
		return flakiness{}
	}
	f.why = fmt.Sprintf("%s passes when afm runs it locally on %s", f.names(), shortSHA(rep.Tip))
	if len(f.tests) > 1 {
		f.why = fmt.Sprintf("%s pass when afm runs them locally on %s", f.names(), shortSHA(rep.Tip))
	}
	return f
}

// passLocally runs each failing test on rep's tip with the merged run's
// one-test command, and says whether every one passed. One it cannot run,
// such as a test whose package the log does not name, counts as failing.
func (b *backend) passLocally(ctx context.Context, rep baseRepair, tests []failedTest) bool {
	r, err := b.st.GetRun(ctx, rep.RunID)
	if err != nil {
		b.cfg.Log.Warn("read the merged run to run its failing tests locally", "run", rep.RunID, "err", err)
		return false
	}
	o, _, err := b.fixOptions(ctx, r, rep.Ticket)
	if err != nil {
		b.cfg.Log.Warn("read the merged run's options to run its failing tests locally", "run", r.ID, "err", err)
		return false
	}
	run := b.cfg.LocalTest
	if run == nil {
		run = testAt
	}
	for _, t := range tests {
		if t.Package == "" {
			return false
		}
		passed, err := run(ctx, o, rep.Tip, t.Name, t.Package)
		if err != nil {
			b.cfg.Log.Info("afm could not run a red base's failing test locally", "repo", rep.Repo, "test", t.Name, "err", err)
			return false
		}
		if !passed {
			return false
		}
	}
	return true
}

// slowTestDraft is the fix ticket afm drafts itself for a flaky failure the
// architect drafted no fix for.
func slowTestDraft(rep baseRepair, f flakiness) diagnosis {
	names := f.names()
	return diagnosis{
		Verdict: verdictFix,
		Summary: fmt.Sprintf("Make %s pass reliably on CI", names),
		Context: fmt.Sprintf("%s failed on %s at %s after afm merged %s and looks flaky: %s.", names, rep.Base, shortSHA(rep.Tip),
			rep.Merge, f.why),
		Criteria: []string{
			fmt.Sprintf("%s passes on CI well within its time limit", names),
			fmt.Sprintf("%s passes 20 runs in a row", names),
		},
		Why: f.why,
	}
}

// rerunJobs are the Actions jobs a re-run of logs starts again: each failed
// check's related jobs, which re-run the check after them, or the check's
// own job.
func rerunJobs(logs []github.FailedCheck) []int64 {
	var out []int64
	for _, f := range logs {
		jobs := []int64{f.JobID}
		if len(f.Related) > 0 {
			jobs = jobs[:0]
			for _, r := range f.Related {
				jobs = append(jobs, r.JobID)
			}
		}
		for _, j := range jobs {
			if j != 0 && !slices.Contains(out, j) {
				out = append(out, j)
			}
		}
	}
	return out
}

// jobRerunner starts a failed Actions job again. *github.Client is one.
type jobRerunner interface {
	Rerun(ctx context.Context, jobID int64) error
}

// rerunFailed re-runs rep's failed jobs once, for by, and returns what it
// did. Once they pass, the base is green and the repair ends.
func (b *backend) rerunFailed(ctx context.Context, rep *baseRepair, by string) string {
	rep.Outcome = fmt.Sprintf("left to %s, the re-run could not start", by)
	if len(rep.Jobs) == 0 {
		return fmt.Sprintf("afm knows no GitHub Actions job of %s to re-run: re-run it on GitHub", rep.Base)
	}
	prs, err := b.cfg.PRs(rep.Repo)
	if err != nil {
		return fmt.Sprintf("afm could not open %s to re-run the failed job: %v", rep.Repo, err)
	}
	rr, ok := prs.(jobRerunner)
	if !ok {
		return fmt.Sprintf("afm cannot re-run jobs in %s: re-run it on GitHub", rep.Repo)
	}
	for _, j := range rep.Jobs {
		if err := rr.Rerun(ctx, j); err != nil {
			return fmt.Sprintf("afm could not re-run the failed job: %v; re-run it on GitHub", err)
		}
	}
	rep.Outcome = fmt.Sprintf("re-ran the failed job once, as %s chose", by)
	return fmt.Sprintf("re-ran the failed job of %s once; once it passes, %s counts as green and afm merges into it again", rep.Base, rep.Base)
}
