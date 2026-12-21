package scheduler

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/golist"
)

// GoPackages answers what a Go test package in a repo's clone reaches, so
// afm can tell a failing test the branch cannot have broken.
type GoPackages interface {
	TestReach(ctx context.Context, pkg string) (golist.Reach, error)
}

// RuleOutsideChange names a rerun of a check whose failing Go tests are all
// in packages the branch neither changes nor reaches through their imports.
const RuleOutsideChange = "failing_tests_outside_change"

// outsideReruns is how many times on one head a check failing outside the
// change is rerun before the builder gets it; a rerun as flaky counts.
const outsideReruns = 2

// reachTimeout bounds one go list, which the scheduler waits on.
const reachTimeout = time.Minute

// goFailure is one Go package that failed in a log, with its failed tests.
type goFailure struct {
	Pkg   string
	Tests []string
}

var (
	// logStamp is the timestamp GitHub Actions puts before each log line.
	logStamp   = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[0-9:.]+Z `)
	failedTest = regexp.MustCompile(`^\s*--- FAIL: (\S+)`)
	failedPkg  = regexp.MustCompile(`^FAIL\t(\S+)`)
	donePkg    = regexp.MustCompile(`^ok\s+\S+`)
)

// goFailures are the Go packages that failed in log, each with the tests
// that failed before its FAIL line; subtests count as their test. ok is
// false when log shows no failed package, or a failed test that no FAIL
// line follows, as a log cut short does: afm cannot tell where it was.
func goFailures(log string) ([]goFailure, bool) {
	var out []goFailure
	var tests []string
	for line := range strings.Lines(log) {
		line = logStamp.ReplaceAllString(strings.TrimRight(line, "\r\n"), "")
		if m := failedTest.FindStringSubmatch(line); m != nil {
			name, _, _ := strings.Cut(m[1], "/")
			if !slices.Contains(tests, name) {
				tests = append(tests, name)
			}
			continue
		}
		if m := failedPkg.FindStringSubmatch(line); m != nil {
			out = append(out, goFailure{Pkg: m[1], Tests: tests})
			tests = nil
			continue
		}
		if donePkg.MatchString(line) {
			tests = nil
		}
	}
	if len(out) == 0 || len(tests) > 0 {
		return nil, false
	}
	return out, true
}

// outsideChange reports whether every Go test that failed in f's logs is in
// a package that reaches none of the changed files, and names those tests
// as package.Test. Anything afm cannot tell (no clone to ask, a package go
// list cannot place, a log with no failed Go test) counts as inside.
func outsideChange(ctx context.Context, pk GoPackages, f github.FailedCheck, changed []string) ([]string, bool) {
	if pk == nil {
		return nil, false
	}
	fails, ok := goFailures(allLogs(f))
	if !ok {
		return nil, false
	}
	var tests []string
	for _, g := range fails {
		rctx, cancel := context.WithTimeout(ctx, reachTimeout)
		r, err := pk.TestReach(rctx, g.Pkg)
		cancel()
		if err != nil || reaches(r, changed) {
			return nil, false
		}
		if len(g.Tests) == 0 {
			tests = append(tests, g.Pkg)
		}
		for _, t := range g.Tests {
			tests = append(tests, g.Pkg+"."+t)
		}
	}
	return tests, true
}

// reaches reports whether a change to any of changed can reach a test that
// reaches r: a file in one of its packages or their test data, one they
// embed, or a file every package may depend on without importing it.
func reaches(r golist.Reach, changed []string) bool {
	for _, f := range changed {
		if global(f) || slices.Contains(r.Files, f) {
			return true
		}
		dir := path.Dir(f)
		for _, d := range r.Dirs {
			if dir == d || strings.HasPrefix(dir+"/", d+"/testdata/") {
				return true
			}
		}
	}
	return false
}

// global reports whether a change to f may reach any test in its module
// without an import: its module files, a schema migration, SQL.
func global(f string) bool {
	base := path.Base(f)
	return base == "go.mod" || base == "go.sum" || base == "go.work" || path.Ext(f) == ".sql" ||
		slices.Contains(strings.Split(f, "/"), "migrations")
}

// rerunOutside reruns the failed checks when every one of them failed only
// in Go tests outside the change and has been rerun fewer than
// outsideReruns times on this head, writing a ci_rerun for each attempt. It
// reports whether it reran them; otherwise the failure is judged as before.
func (s *Scheduler) rerunOutside(ctx context.Context, l *loop, key string, st github.CIStatus) bool {
	w := l.waiting[key]
	pk := s.lane(key).Packages
	tests := map[string][]string{}
	for _, f := range st.Failed {
		if f.JobID == 0 || isCriterion(f) || isReview(f.Name, s.cfg.ReviewChecks) || w.ci.verdicts[f.Name] != "" {
			return false
		}
		// Judged before the cap, so a fix round can say it failed outside
		// the change on every attempt.
		t, ok := s.outsideOf(ctx, l, key, pk, f, st.Changed)
		if !ok || l.waiting[key].ci.flaky[f.Name] >= outsideReruns {
			return false
		}
		tests[f.Name] = t
	}
	if len(tests) == 0 {
		return false
	}
	w = l.waiting[key]
	if w.ci.reran == nil {
		w.ci.reran = map[string]int64{}
	}
	if w.ci.flaky == nil {
		w.ci.flaky = map[string]int{}
	}
	attempt := 0
	why := map[string]string{}
	for _, f := range st.Failed {
		if err := s.lane(key).CI.Rerun(ctx, f.JobID); err != nil {
			s.log.Warn("rerun a check that failed outside the change", "ticket", key, "check", f.Name, "err", err)
			l.waiting[key] = w
			return true
		}
		w.ci.reran[f.Name] = f.JobID
		w.ci.flaky[f.Name]++
		attempt = max(attempt, w.ci.flaky[f.Name])
		why[f.Name] = fmt.Sprintf("%s%s (rerun %d of %d)", whyOutside, strings.Join(tests[f.Name], ", "), w.ci.flaky[f.Name], outsideReruns)
	}
	w.ci.said = EventCIRerun
	l.waiting[key] = w
	s.ciEvent(ctx, key, EventCIRerun, ciBody{PR: w.pr, Head: st.HeadSHA, Checks: checkNames(st.Failed), Why: why, Tests: tests,
		Attempt: attempt, Rule: RuleOutsideChange, Rules: w.ci.rules})
	s.log.Info("CI failed only in tests outside the change; rerun", "ticket", key, "pr", w.pr, "attempt", attempt)
	return true
}

// outsideOf is outsideChange for one failed job, asked once a job.
func (s *Scheduler) outsideOf(ctx context.Context, l *loop, key string, pk GoPackages, f github.FailedCheck, changed []string) ([]string, bool) {
	w := l.waiting[key]
	if v, ok := w.ci.outside[f.JobID]; ok {
		return v.tests, v.ok
	}
	tests, ok := outsideChange(ctx, pk, f, changed)
	if w.ci.outside == nil {
		w.ci.outside = map[int64]outsideVerdict{}
	}
	w.ci.outside[f.JobID] = outsideVerdict{tests: tests, ok: ok}
	l.waiting[key] = w
	return tests, ok
}

// outsideVerdict is outsideChange's answer for one failed job.
type outsideVerdict struct {
	tests []string
	ok    bool
}

// outsideNotes are the notes a fix round carries for each failed check
// that was rerun outsideReruns times and failed outside the change each
// time, so the builder knows it is no longer treated as flaky.
func outsideNotes(ci ciState, failed []github.FailedCheck) map[string]string {
	notes := map[string]string{}
	for _, f := range failed {
		v, ok := ci.outside[f.JobID]
		if !ok || !v.ok || ci.flaky[f.Name] < outsideReruns {
			continue
		}
		notes[f.Name] = fmt.Sprintf("it failed on all %d attempts on this commit, each time only in tests outside the change (%s), "+
			"so afm no longer treats it as flaky", ci.flaky[f.Name]+1, strings.Join(v.tests, ", "))
	}
	return notes
}

// whyOutside begins why a check failing outside the change was rerun.
const whyOutside = "its failing Go tests are in packages the branch neither changes nor reaches through their imports: "
