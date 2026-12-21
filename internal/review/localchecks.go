package review

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// localNote tells QA the checks the repo runs only locally and afm's record
// of each on the commit under review. Such a check never reports
// on a pull request, so a criterion it shows is met by afm's record of the
// builder's run_check run, which the CI step reads, never by GitHub.
func (g *Gate) localNote(ctx context.Context, in Input) string {
	if len(g.cfg.LocalChecks) == 0 {
		return ""
	}
	head := ""
	if t := readTree(ctx, in.Dir); t != nil {
		head = t.Head
	}
	var b strings.Builder
	b.WriteString("\nThese checks run only locally, never on pull requests, so the gate did not run them and CI never will. " +
		"For a criterion one of them shows, list it in ci_step with check set to its name: afm meets it by its recorded run " +
		"on the pull request's head, never by waiting for GitHub. A builder's claim that it passed is not a record. " +
		"afm's record of each on this commit:\n\n")
	for _, c := range g.cfg.LocalChecks {
		b.WriteString("- " + localRunLine(c, g.lastLocal(ctx, in.Key, c), head) + "\n")
	}
	return b.String()
}

// localRan is afm's record of each local-only check that passed on the
// commit under review, for the gate skill's ran-checks file.
func (g *Gate) localRan(ctx context.Context, in Input) []gatenotes.Ran {
	if len(g.cfg.LocalChecks) == 0 {
		return nil
	}
	t := readTree(ctx, in.Dir)
	if t == nil {
		return nil
	}
	var out []gatenotes.Ran
	for _, c := range g.cfg.LocalChecks {
		if r := g.lastLocal(ctx, in.Key, c); onCommit(r, t.Head) && r.Passed {
			out = append(out, gatenotes.Ran{Name: c.Name, Command: r.Command, Commit: t.Head, Passed: true})
		}
	}
	return out
}

func (g *Gate) lastLocal(ctx context.Context, key string, c Check) *checkrun.Result {
	if g.cfg.LastResult == nil {
		return nil
	}
	r, ok := g.cfg.LastResult(ctx, key, c.Name)
	if !ok {
		return nil
	}
	return &r
}

// onCommit reports whether r ran on head, on a clean worktree it did not
// change.
func onCommit(r *checkrun.Result, head string) bool {
	return r != nil && head != "" && r.Before != nil && r.After != nil &&
		r.Before.Head == head && r.Before.Clean() && r.After.Same(*r.Before)
}

// localRunLine is afm's record of c on head, or that it has none.
func localRunLine(c Check, r *checkrun.Result, head string) string {
	if !onCommit(r, head) {
		return c.Name + ": no run recorded by afm on this commit"
	}
	verdict := map[bool]string{true: "passed", false: "failed"}[r.Passed]
	return fmt.Sprintf("%s: %s on %s in %s (run by %s through run_check, recorded by afm)",
		c.Name, verdict, shortSHA(head), r.Took.Round(time.Second), r.By)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
