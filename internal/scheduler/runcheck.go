package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// EventCheckUnfinished records a builder that reported blocked only because
// a check did not finish in its session, which afm runs itself instead.
const EventCheckUnfinished = "check_unfinished"

// checkLister is a review gate that says which checks it runs.
// *review.Gate is one.
type checkLister interface {
	CheckList() review.CheckList
}

// checkSet is the ticket's checks as its lane's gate runs them, in its
// worktree with its stack's environment. ok is false for a gate that does
// not say.
func (j *job) checkSet() (checkrun.Set, bool) {
	g, ok := j.lane().Gate.(checkLister)
	if !ok {
		return checkrun.Set{}, false
	}
	l := g.CheckList()
	set := checkrun.Set{Dir: j.sb.Dir, Env: sandboxEnv(j.sb), TestCommand: l.TestCommand, TestCommands: j.s.cfg.TestCommands,
		RepeatMax: j.s.cfg.CheckRepeatMax, Timeout: l.Timeout}
	for _, c := range l.Checks {
		set.Checks = append(set.Checks, checkrun.Check{Name: c.Name, Command: c.Command})
	}
	for _, c := range l.StackChecks {
		set.Checks = append(set.Checks, checkrun.Check{Name: c.Name, Command: c.Command, InStack: true})
	}
	for _, cmd := range j.s.cfg.LocalChecks {
		if !slices.ContainsFunc(set.Checks, func(c checkrun.Check) bool { return c.Name == cmd }) {
			set.Checks = append(set.Checks, checkrun.Check{Name: cmd, Command: cmd, Local: true})
		}
	}
	return set, true
}

// recordChecks records the ticket's checks where the hub's run_check finds
// them. The worktree and stack are named for the ticket, so the record holds
// for every later round of its build.
func (j *job) recordChecks(ctx context.Context, set checkrun.Set) {
	b, err := json.Marshal(set)
	if err == nil {
		_, err = j.s.d.Store.AppendEvent(ctx, store.Event{RunID: j.s.cfg.RunID, Kind: checkrun.EventChecks, Subject: j.t.Key, Body: string(b)})
	}
	if err != nil {
		j.s.log.Warn("record the ticket's checks", "ticket", j.t.Key, "err", err)
	}
}

// checksBrief names the run's checks, which the builder runs by name with
// run_check.
func checksBrief(set checkrun.Set) string {
	var names, local []string
	for _, c := range set.Checks {
		if c.Local {
			local = append(local, c.Name)
		} else {
			names = append(names, c.Name)
		}
	}
	var b strings.Builder
	if len(names) > 0 {
		one := ""
		if set.TestCommand != "" || len(set.TestCommands) > 0 {
			one = " For one test, give run_check the test and its package instead."
		}
		fmt.Fprintf(&b, "\nThe run's checks are %s: give run_check one of these names.%s\n", strings.Join(names, ", "), one)
	}
	b.WriteString(testCommandsBrief(set))
	if len(local) > 0 {
		fmt.Fprintf(&b, "\nThe repo runs %s only locally, never on pull requests. When a criterion needs one, run it with "+
			"run_check on your committed work: afm records its command, result and commit, cites it in the pull request and "+
			"meets the criterion by it. A claim in the pull request is not enough, nor is a run in your own shell.\n", strings.Join(local, ", "))
	}
	return b.String()
}

// testCommandsBrief names the run's named one-test commands, which the
// builder picks with run_check's test_command, and its repeat option
func testCommandsBrief(set checkrun.Set) string {
	if set.TestCommand == "" && len(set.TestCommands) == 0 {
		return ""
	}
	var b strings.Builder
	if len(set.TestCommands) > 0 {
		b.WriteString("\nThe run names one-test commands for its test runners: give run_check the name in test_command, with the test and its package:\n")
		for _, name := range checkrun.TestCommandNames(set.TestCommands) {
			fmt.Fprintf(&b, "- %s: %s\n", name, example(set.TestCommands[name]))
		}
		if set.TestCommand != "" {
			fmt.Fprintf(&b, "It runs %s when test_command is empty.\n", example(set.TestCommand))
		}
	}
	fmt.Fprintf(&b, "\nTo run one test many times, as a criterion asking for N runs in a row needs, give run_check repeat (at most %d). "+
		"afm runs it that many times, says how many passed with the first failure's output, and records each run on your commit.\n",
		cmp.Or(set.RepeatMax, checkrun.DefaultRepeatMax))
	return b.String()
}

// example is a one-test template as a person reads it, or as written when
// it does not parse.
func example(tmpl string) string {
	t, err := testcmd.Parse(tmpl)
	if err != nil {
		return tmpl
	}
	return t.Example()
}

var (
	checkWords = regexp.MustCompile(`(?i)\b(checks?|tests?|suite|make \w+|pytest|go test|run)\b`)
	unfinished = regexp.MustCompile(`(?i)\bdid ?n[o']t (finish|complete|return)|\bnever (finished|completed|returned)\b|` +
		`\b(never|could ?n[o']t|did ?n[o']t) (see|saw|seen|wait for) (it |them |the \w+ )?(finish|complete)|` +
		`\bkilled\b|\btimed out\b|\bstill running\b|\bunfinished\b|\bbefore (it|they) finished\b`)
)

// unfinishedCheck reports whether a blocked report's summary says a check
// or test run did not finish where the builder could see it.
func unfinishedCheck(summary string) bool {
	return checkWords.MatchString(summary) && unfinished.MatchString(summary)
}

// checkUnfinished takes a blocked report that is only a check the builder
// could not see finish as done, since the review gate runs every check
// next, and records why. Any other report is returned as it was.
func (j *job) checkUnfinished(ctx context.Context, rep *runtime.Report) *runtime.Report {
	if rep.Status != "blocked" || !unfinishedCheck(rep.Summary) ||
		len(j.s.reportedNeeds(j.t.Key, &reportedError{status: rep.Status, summary: rep.Summary})) > 0 {
		return rep
	}
	body, _ := json.Marshal(map[string]string{"summary": rep.Summary})
	if _, err := j.s.d.Store.AppendEvent(ctx, store.Event{RunID: j.s.cfg.RunID, Kind: EventCheckUnfinished, Subject: j.t.Key, Body: string(body)}); err != nil {
		j.s.log.Warn("record an unfinished check", "ticket", j.t.Key, "err", err)
	}
	j.s.log.Info("builder could not see a check finish; afm runs the checks", "ticket", j.t.Key)
	return &runtime.Report{Status: "done", Summary: "The builder could not see a check finish, so afm ran the checks itself. " + rep.Summary}
}
