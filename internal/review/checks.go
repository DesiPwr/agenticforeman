package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
	"github.com/DesiPwr/agenticforeman/internal/safeenv"
)

// CheckResult is a failed check and the tail of what it printed. Host,
// when set, is the host-side cause it failed for, one of the Host causes:
// then it is not the builder's to fix.
type CheckResult struct {
	Name   string
	Output string
	Host   string
}

const outputTail = 8 << 10

// runChecks runs every check, so the builder sees all failures at once, and
// returns the ones that failed and every check's result with the commit it
// holds on. A check whose last result still holds, as one the builder ran
// with run_check just before its turn ended, counts as passed without
// running again.
func (g *Gate) runChecks(ctx context.Context, in Input) ([]CheckResult, []gatenotes.Ran) {
	var failed []CheckResult
	var ran []gatenotes.Ran
	add := func(c Check, out string, ok bool, commit, host string) {
		ran = append(ran, gatenotes.Ran{Name: c.Name, Command: c.Command, Commit: commit, Passed: ok})
		if !ok {
			failed = append(failed, CheckResult{Name: c.Name, Output: out, Host: host})
		}
	}
	for _, c := range g.cfg.Checks {
		host := ""
		out, ok, commit := g.check(ctx, in, c, "", func() (string, bool) {
			out, ok, h := g.runCheck(ctx, in, c)
			host = h
			return out, ok
		})
		add(c, out, ok, commit, host)
	}
	stack := g.stack(ctx, in.Key)
	for _, c := range preparersFirst(g.cfg.StackChecks) {
		host := ""
		out, ok, commit := g.check(ctx, in, c, stack, func() (string, bool) {
			rc, err := g.cfg.InStack.RunInStack(ctx, in.Key, c.Name, c.Command, g.timeout())
			if err != nil {
				return tail(strings.TrimSpace(rc.Output + "\n" + err.Error())), false
			}
			host = StackHostCause(rc)
			return rc.Output, rc.Passed
		})
		add(c, out, ok, commit, host)
	}
	return failed, append(ran, g.localRan(ctx, in)...)
}

// preparersFirst is checks with those that prepare the stack moved ahead of
// the rest, each group in its own order, so a new stack is set up before
// anything runs in it.
func preparersFirst(checks []Check) []Check {
	out := slices.Clone(checks)
	slices.SortStableFunc(out, func(a, b Check) int {
		switch {
		case a.PreparesStack == b.PreparesStack:
			return 0
		case a.PreparesStack:
			return -1
		default:
			return 1
		}
	})
	return out
}

// stack names the ticket's stack as it is now, or "" when unknown.
func (g *Gate) stack(ctx context.Context, key string) string {
	if g.cfg.Stack == nil {
		return ""
	}
	return g.cfg.Stack(ctx, key)
}

// check reuses c's last result when it still holds, or runs it with run,
// recording its start and end as run_check's runner does, so afm status and
// the event log show the ticket in its checks. stack names the stack an
// in-stack check runs in. It also gives the commit the result holds on:
// none when the check moved HEAD or it could not be read.
func (g *Gate) check(ctx context.Context, in Input, c Check, stack string, run func() (string, bool)) (string, bool, string) {
	if head, ok := g.reuse(ctx, in, c, stack); ok {
		return "", true, head
	}
	res := checkrun.Result{Name: c.Name, Command: c.Command, By: checkrun.ByGate, Stack: stack}
	g.watch(ctx, in, c.Name, func() {
		res.Before = readTree(ctx, in.Dir)
		res.At = time.Now().UTC()
		g.recordJSON(ctx, in.Key, checkrun.EventStarted, checkrun.Started{Name: c.Name, Command: c.Command, Timeout: g.timeout(), At: res.At})
		res.Output, res.Passed = run()
		res.Took = time.Since(res.At)
		res.After = readTree(ctx, in.Dir)
	})
	g.recordJSON(ctx, in.Key, checkrun.EventFinished, res)
	return res.Output, res.Passed, heldOn(res)
}

// heldOn is the commit a check's result holds on: the one it started and
// ended on, or none when it moved HEAD or the worktree could not be read.
func heldOn(res checkrun.Result) string {
	if res.Before == nil || res.After == nil || res.Before.Head != res.After.Head {
		return ""
	}
	return res.After.Head
}

// reuse reports whether c's last result passed, ran c's command, and still
// holds on the worktree as it is now, and records that the gate counts it.
// A check that prepares the stack must also have run in stack, the one the
// ticket has now: a stack created since has none of what it built. It also
// gives the commit that result holds on.
func (g *Gate) reuse(ctx context.Context, in Input, c Check, stack string) (string, bool) {
	if g.cfg.LastResult == nil {
		return "", false
	}
	last, ok := g.cfg.LastResult(ctx, in.Key, c.Name)
	if !ok || !last.Passed || last.Command != c.Command {
		return "", false
	}
	if c.PreparesStack && (stack == "" || last.Stack != stack) {
		return "", false
	}
	now := readTree(ctx, in.Dir)
	if now == nil || !last.Unchanged(*now) {
		return "", false
	}
	g.recordJSON(ctx, in.Key, checkrun.EventReused, checkrun.Reused{
		Name: c.Name, Request: last.Request, Ran: last.By, Head: now.Head, Stack: last.Stack, By: checkrun.ByGate, At: time.Now().UTC(),
	})
	return now.Head, true
}

// readTree is dir's state, or nil when it cannot be read: a check is then
// never reused, and its result never can be.
func readTree(ctx context.Context, dir string) *checkoutput.Tree {
	t, err := checkoutput.ReadTree(ctx, dir)
	if err != nil {
		return nil
	}
	return &t
}

// recordJSON records v as an event about the ticket, when the gate records.
func (g *Gate) recordJSON(ctx context.Context, key, kind string, v any) {
	if g.cfg.Record == nil {
		return
	}
	body, err := json.Marshal(v)
	if err != nil {
		return
	}
	g.cfg.Record(ctx, key, kind, string(body))
}

// watch runs check and records the files it, or the stack it ran in, wrote
// in the worktree, so afm keeps them out of the builder's commits. A record
// that cannot be made leaves the check's result as it is. Its mark carries
// the gate's check timeout, so one a conductor that died mid-gate left
// behind holds the builder's commands no longer than that plus a minute.
func (g *Gate) watch(ctx context.Context, in Input, name string, check func()) {
	w, err := checkoutput.RunMarked(ctx, in.Dir, checkoutput.Running{Check: name, Timeout: g.timeout()}, check)
	if w.Waited != nil {
		w.Waited.Ticket = in.Key
		g.recordJSON(ctx, in.Key, checkoutput.EventWaited, w.Waited)
	}
	if err != nil || len(w.Files) == 0 {
		return
	}
	g.recordJSON(ctx, in.Key, checkoutput.EventWrote, w)
}

// runCheck runs one check under the timeout, in its own process group so
// whatever it started is stopped when it ends, with the ticket's sandbox
// environment. The check runs the builder's code, so it gets no afm keys.
func (g *Gate) runCheck(ctx context.Context, in Input, c Check) (string, bool, string) {
	return runCheck(ctx, in.Dir, in.Env, c.Command, g.timeout(), g.cfg.Groups)
}

// RunCheck runs one check command in dir as the gate does, with env added,
// and returns the end of its output and whether it passed. A stack try
// runs its plain checks with it, so they pass or fail as a run's would.
func RunCheck(ctx context.Context, dir string, env []string, command string, limit time.Duration) (string, bool) {
	out, ok, _ := runCheck(ctx, dir, env, command, limit, nil)
	return out, ok
}

// runCheck is RunCheck, recording the check's process group with rec, and
// giving the host-side cause of a failure that had one.
func runCheck(ctx context.Context, dir string, env []string, command string, limit time.Duration,
	rec *checkproc.Recorder) (string, bool, string) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	//nolint:gosec // G204: the repo's own configured check command.
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = safeenv.Without(append(os.Environ(), env...))
	var raw bytes.Buffer
	cmd.Stdout, cmd.Stderr = &raw, &raw
	err := checkproc.Run(ctx, cmd, rec)
	out := tail(raw.String())
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("%s%v\n%s", timedOutLine, limit, out), false, HostTimedOut
	}
	return out, err == nil, plainHostCause(ctx.Err(), err)
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > outputTail {
		s = "...\n" + s[len(s)-outputTail:]
	}
	return s
}
