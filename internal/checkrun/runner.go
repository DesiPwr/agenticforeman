package checkrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// Store is what the runner reads requests from and writes results to.
// *store.Store is one.
type Store interface {
	Lister
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	ListEvents(ctx context.Context, runID, afterID int64) ([]store.Event, error)
	LastEventID(ctx context.Context, runID int64) (int64, error)
	SendMessage(ctx context.Context, m store.Message) (store.Message, error)
}

// Config is one run's runner. Poll is how often it looks for requests
// (zero: every second), Flush how often a running check's output is
// recorded (zero: every five seconds), and Grace how long a result waits
// for its asker to take it before it goes to their inbox (zero: ten
// seconds). Docker runs in-stack checks; nil is the docker CLI. Disk, when
// set, holds each check until both disks have room and stops one that
// takes either under its floor, with its stack.
type Config struct {
	RunID  int64
	Docker sandbox.Docker
	Disk   *disk.Guard
	Poll   time.Duration
	Flush  time.Duration
	Grace  time.Duration
	Log    *slog.Logger
	Now    func() time.Time
	// Groups, when set, records each host check's process group while it
	// runs, so a restart stops one this afm left behind.
	Groups checkproc.Groups
	// Skip, when set, names tickets this runner leaves alone: on the
	// conductor, a ticket a worker machine holds, whose worktree and
	// check runner are on that worker. nil runs every one.
	Skip func(ctx context.Context, key string) bool
	// Timeout, when set, is the run's check timeout as its settings last
	// set it, read for each check. More than zero, it replaces the one the
	// ticket's checks were recorded with when its build started, so a
	// change made while the run goes on reaches the next check.
	Timeout func() time.Duration
	// Admit, when set, holds each in-stack check until the conductor's
	// check queue admits it, before its timeout starts, and is told what
	// it ran.
	Admit sandbox.Admitter
	// Held, when set, says whether an operator's afm hold holds the ticket
	// now, and who held it. A held ticket's checks are stopped and its new
	// requests refused.
	Held func(ctx context.Context, key string) (by string, held bool)
}

// From is who a result sent to an inbox comes from.
const From = "afm"

// Runner runs the checks a run's agents ask for, in the conductor, so a
// check goes on whatever happens to the agent's session.
type Runner struct {
	st    Store
	cfg   Config
	after int64 // the last event read
}

// New returns a runner for cfg's run, which runs each request made from now
// on. One made before belongs to an earlier conductor, whose asker gave up
// on it.
func New(ctx context.Context, st Store, cfg Config) (*Runner, error) {
	if st == nil || cfg.RunID <= 0 {
		return nil, errors.New("checkrun: a store and a run are required")
	}
	after, err := st.LastEventID(ctx, cfg.RunID)
	if err != nil {
		return nil, fmt.Errorf("checkrun: read the run's last event: %w", err)
	}
	cfg.Poll = cmp.Or(cfg.Poll, time.Second)
	cfg.Flush = cmp.Or(cfg.Flush, 5*time.Second)
	cfg.Grace = cmp.Or(cfg.Grace, 10*time.Second)
	if cfg.Docker == nil {
		cfg.Docker = sandbox.CLI()
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Runner{st: st, cfg: cfg, after: after}, nil
}

// Run runs each request, at once and side by side, until ctx ends, and
// waits for the checks it started.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	t := time.NewTicker(r.cfg.Poll)
	defer t.Stop()
	for {
		evs, err := r.st.ListEvents(ctx, r.cfg.RunID, r.after)
		if err != nil && ctx.Err() == nil {
			r.cfg.Log.Warn("read check requests", "err", err)
		}
		for _, e := range evs {
			r.after = e.ID
			if e.Kind == EventRequested && (r.cfg.Skip == nil || !r.cfg.Skip(ctx, e.Subject)) {
				wg.Go(func() { r.handle(ctx, e) })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// handle runs one request and hands its result over.
func (r *Runner) handle(ctx context.Context, e store.Event) {
	var q Request
	if err := json.Unmarshal([]byte(e.Body), &q); err != nil {
		r.cfg.Log.Warn("read check request", "event", e.ID, "err", err)
		return
	}
	res := r.run(ctx, e, q)
	res.Request, res.By = e.ID, q.By
	r.record(ctx, e.Subject, EventFinished, res)
	r.deliver(ctx, e.Subject, q, res)
}

// run runs the request's check unless the operator holds its ticket, and
// stops it if they hold it while it runs.
func (r *Runner) run(ctx context.Context, e store.Event, q Request) Result {
	if by, held := r.held(ctx, e.Subject); held {
		return r.refuseHeld(ctx, e, q, by)
	}
	hctx, stop := r.untilHeld(ctx, e.Subject)
	res := r.execute(hctx, e.ID, e.Subject, q)
	stop()
	if by, held := heldStopped(hctx); held {
		r.cancelHeld(ctx, e.Subject, e.ID, res.Name, by)
		res.Passed, res.Output = false, heldOutput(e.Subject, by, true, res.Output)
	}
	return res
}

// execute runs the request's check, or says why it could not.
func (r *Runner) execute(ctx context.Context, id int64, key string, q Request) Result {
	start := r.cfg.Now()
	failed := func(err error) Result {
		return Result{Name: requestName(q), Output: err.Error(), At: start}
	}
	set, err := r.set(ctx, key)
	if err != nil {
		return failed(err)
	}
	c, err := r.resolve(ctx, key, set, q)
	if err != nil {
		return failed(err)
	}
	n, err := repeats(set, q)
	if err != nil {
		return failed(err)
	}
	if err := r.cfg.Disk.Wait(ctx, key); err != nil {
		return failed(err)
	}
	start = r.cfg.Now()
	r.record(ctx, key, EventStarted, Started{Request: id, Name: c.Name, Command: c.Command, Timeout: set.Timeout * time.Duration(n), At: start})
	res := Result{Name: c.Name, Command: c.Command, At: start}
	mark := checkoutput.Running{Check: c.Name, Request: id, Timeout: set.Timeout * time.Duration(n)}
	r.watch(ctx, key, set.Dir, mark, func() {
		res.Before = readTree(ctx, set.Dir)
		defer func() { res.After = readTree(ctx, set.Dir) }()
		if n == 1 {
			res.Passed, res.Output, err = r.once(ctx, key, id, set, c, q.By)
			return
		}
		err = r.repeat(ctx, key, id, set, c, q.By, n, &res)
	})
	if err != nil {
		return failed(err)
	}
	res.Took = r.cfg.Now().Sub(start)
	return res
}

// repeats is how many times q runs: once unless it asks for more, and never
// more than the run's cap.
func repeats(set Set, q Request) (int, error) {
	most := cmp.Or(set.RepeatMax, DefaultRepeatMax)
	switch {
	case q.Repeat < 0:
		return 0, fmt.Errorf("repeat must be 1 or more, not %d", q.Repeat)
	case q.Repeat > most:
		return 0, fmt.Errorf("repeat %d is more than this run allows: ask for at most %d", q.Repeat, most)
	}
	return max(q.Repeat, 1), nil
}

// once runs c one time.
func (r *Runner) once(ctx context.Context, key string, id int64, set Set, c Check, by string) (bool, string, error) {
	if c.InStack {
		return r.inStack(ctx, key, id, c, set.Timeout, by)
	}
	w := r.streamer(ctx, key, id, c.Name)
	out, passed := r.guardedHost(ctx, set, c.Command, w)
	w.stop()
	return passed, out, nil
}

// repeat runs c n times, every one of them however the earlier ones went,
// recording each run with the commit it ran on in res. It passed
// only when every run did; its output says how many passed, with the first
// failure's output, or the last run's when none failed.
func (r *Runner) repeat(ctx context.Context, key string, id int64, set Set, c Check, by string, n int, res *Result) error {
	res.Repeat = n
	first, firstRun, last := "", 0, ""
	for i := 1; i <= n && ctx.Err() == nil; i++ {
		// The first run waited for the disk as the request started.
		if i > 1 {
			if err := r.cfg.Disk.Wait(ctx, key); err != nil {
				return err //nolint:wrapcheck // the guard says what it waited for
			}
		}
		run, out, err := r.recordedRun(ctx, key, id, set, c, by)
		if err != nil {
			return err
		}
		res.Runs, last = append(res.Runs, run), out
		if run.Passed {
			res.PassedRuns++
		} else if firstRun == 0 {
			first, firstRun = out, i
		}
	}
	res.Passed = res.PassedRuns == n
	res.Output = repeatOutput(res.PassedRuns, n, firstRun, first, last)
	return nil
}

// recordedRun runs c once and says how it went and on which commit.
func (r *Runner) recordedRun(ctx context.Context, key string, id int64, set Set, c Check, by string) (Run, string, error) {
	before, at := readTree(ctx, set.Dir), r.cfg.Now()
	passed, out, err := r.once(ctx, key, id, set, c, by)
	if err != nil {
		return Run{}, "", err
	}
	after := readTree(ctx, set.Dir)
	run := Run{Passed: passed, Took: r.cfg.Now().Sub(at)}
	if before != nil {
		run.Head, run.Clean = before.Head, before.Clean() && after != nil && after.Same(*before)
	}
	return run, out, nil
}

// repeatOutput says how many of n runs passed, with the first failure's
// output, or the last run's when none failed.
func repeatOutput(passed, n, firstRun int, first, last string) string {
	out := fmt.Sprintf("%d of %d runs passed.", passed, n)
	if firstRun > 0 {
		return tail(fmt.Sprintf("%s Run %d failed first:\n%s", out, firstRun, first))
	}
	return tail(out + " The last run printed:\n" + last)
}

// watch runs check in dir and records the files it, or the stack it ran
// in, wrote there, so afm keeps them out of the builder's commits.
func (r *Runner) watch(ctx context.Context, key, dir string, mark checkoutput.Running, check func()) {
	name := mark.Check
	w, err := checkoutput.RunMarked(ctx, dir, mark, check)
	if w.Waited != nil {
		w.Waited.Ticket = key
		r.record(ctx, key, checkoutput.EventWaited, w.Waited)
	}
	if err != nil {
		r.cfg.Log.Warn("record what a check wrote", "ticket", key, "check", name, "err", err)
		return
	}
	if len(w.Files) > 0 {
		r.record(ctx, key, checkoutput.EventWrote, w)
	}
}

// readTree is dir's state, or nil when it cannot be read, so the result
// says nothing about the tree it ran on and is never reused.
func readTree(ctx context.Context, dir string) *checkoutput.Tree {
	t, err := checkoutput.ReadTree(ctx, dir)
	if err != nil {
		return nil
	}
	return &t
}

// set is the conductor's last record of the ticket's checks, with the run's
// current check timeout when it has one.
func (r *Runner) set(ctx context.Context, key string) (Set, error) {
	evs, err := r.st.ListSubjectEvents(ctx, r.cfg.RunID, key, EventChecks)
	if err != nil {
		return Set{}, fmt.Errorf("read %s's checks: %w", key, err)
	}
	if len(evs) == 0 {
		return Set{}, fmt.Errorf("afm has no record of %s's checks: its build has not started", key)
	}
	var s Set
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &s); err != nil {
		return Set{}, fmt.Errorf("read %s's checks: %w", key, err)
	}
	if r.cfg.Timeout != nil {
		s.Timeout = cmp.Or(r.cfg.Timeout(), s.Timeout)
	}
	s.Timeout = cmp.Or(s.Timeout, 30*time.Minute)
	return s, nil
}

// resolve is the check a request names, or its one test filled into a
// one-test command: the one it names, else the run's own, else the stack's.
func (r *Runner) resolve(ctx context.Context, key string, set Set, q Request) (Check, error) {
	if q.Check != "" {
		names := make([]string, len(set.Checks))
		for i, c := range set.Checks {
			if c.Name == q.Check {
				return c, nil
			}
			names[i] = c.Name
		}
		return Check{}, fmt.Errorf("no check named %q; the run's checks are: %s", q.Check, strings.Join(names, ", "))
	}
	if q.TestCommand != "" {
		return named(set, q)
	}
	tmpl, inStack, err := r.oneTestCommand(ctx, key, set)
	if err != nil {
		return Check{}, err
	}
	t, err := testcmd.Parse(tmpl)
	if err != nil {
		return Check{}, fmt.Errorf("the run's one-test command: %w", err)
	}
	cmd, err := t.Fill(q.Test, q.Package)
	if err != nil {
		return Check{}, fmt.Errorf("want %s: %w", t.Example(), err)
	}
	return Check{Name: "test " + q.Test, Command: cmd, InStack: inStack}, nil
}

// oneTestCommand is the one-test command for a request that names none,
// and whether it runs in the stack: the project's own, given as
// the run's test command or as its only named one; else the stack recipe's,
// in the stack; else afm's Go default, only in a Go module. A run's test
// command equal to the Go default is taken as the default, since a run
// that gives none gets it, so it never beats the stack's or runs outside Go.
func (r *Runner) oneTestCommand(ctx context.Context, key string, set Set) (string, bool, error) {
	if set.TestCommand != "" && set.TestCommand != GoTestCommand {
		return set.TestCommand, false, nil
	}
	if len(set.TestCommands) == 1 {
		for _, tmpl := range set.TestCommands {
			return tmpl, false, nil
		}
	}
	if st, err := r.stack(ctx, key); err == nil && st.TestCommand != "" {
		return st.TestCommand, true, nil
	}
	if set.TestCommand == GoTestCommand && goModule(set.Dir) {
		return GoTestCommand, false, nil
	}
	if len(set.TestCommands) > 1 {
		return "", false, fmt.Errorf("no one-test command runs when test_command is empty: name one of the run's in test_command: %s",
			strings.Join(TestCommandNames(set.TestCommands), ", "))
	}
	if set.TestCommand == GoTestCommand {
		return "", false, errors.New("the run has no one-test command for this repo: it is not a Go module, so afm's go test default " +
			"does not apply, and neither the project's test_commands nor the stack recipe's test_command is set. " +
			"Run one of its checks by name, or ask the operator to set one of those")
	}
	return "", false, errors.New("the run has no one-test command: neither the project's test_commands nor the stack recipe's " +
		"test_command is set. Run one of its checks by name")
}

// goModule reports whether dir is the root of a Go module.
func goModule(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil
}

// named is q's one test filled into the run's one-test command q names
// . An unknown name is refused with the names the run has.
func named(set Set, q Request) (Check, error) {
	tmpl, ok := set.TestCommands[q.TestCommand]
	if !ok {
		if len(set.TestCommands) == 0 {
			return Check{}, fmt.Errorf("no one-test command named %q: the run names none; leave test_command empty for its own", q.TestCommand)
		}
		return Check{}, fmt.Errorf("no one-test command named %q; the run's are: %s", q.TestCommand, strings.Join(TestCommandNames(set.TestCommands), ", "))
	}
	t, err := testcmd.Parse(tmpl)
	if err != nil {
		return Check{}, fmt.Errorf("the run's one-test command %s: %w", q.TestCommand, err)
	}
	cmd, err := t.Fill(q.Test, q.Package)
	if err != nil {
		return Check{}, fmt.Errorf("want %s: %w", t.Example(), err)
	}
	return Check{Name: q.TestCommand + " test " + q.Test, Command: cmd}, nil
}

// TestCommandNames are the names of the named one-test commands, sorted.
func TestCommandNames(cmds map[string]string) []string {
	return slices.Sorted(maps.Keys(cmds))
}

// inStack runs c in the ticket's stack and records it as the stack's
// checks are recorded. Its output comes at the end: docker gives it then.
func (r *Runner) inStack(ctx context.Context, key string, id int64, c Check, timeout time.Duration, by string) (bool, string, error) {
	st, err := r.stack(ctx, key)
	if err != nil {
		return false, "", err
	}
	done, err := r.admit(ctx, key, id, c.Name)
	if err != nil {
		return false, "", err //nolint:wrapcheck // it names the check
	}
	rc, stopped := sandbox.RunGuarded(ctx, r.cfg.Docker, st, r.cfg.Disk, c.Name, c.Command, timeout, r.cfg.Now)
	done(ctx, rc)
	rc.By = by
	r.record(ctx, key, sandbox.EventStackCheck, rc)
	if stopped != "" {
		st.Health, st.Reason = sandbox.HealthRemoved, stopped
		r.record(ctx, key, sandbox.EventStack, st)
	}
	return rc.Passed, rc.Output, nil
}

// admit waits for the check queue to admit request id's check, recording
// the wait's start and end, so whoever waits on the result does not count
// the wait against the check's timeout.
func (r *Runner) admit(ctx context.Context, key string, id int64, name string) (func(context.Context, sandbox.CheckRun), error) {
	if r.cfg.Admit == nil {
		return sandbox.Admit(ctx, nil, key, name) //nolint:wrapcheck // it names the check
	}
	r.record(ctx, key, EventQueued, Queued{Request: id, Name: name, Waiting: true, At: r.cfg.Now()})
	defer func() { r.record(ctx, key, EventQueued, Queued{Request: id, Name: name, At: r.cfg.Now()}) }()
	return sandbox.Admit(ctx, r.cfg.Admit, key, name) //nolint:wrapcheck // it names the check
}

// guardedHost runs a host check while the disk guard watches, stopping it
// when it takes either disk under the floor. A host check has no stack to
// remove; what it wrote stays for its builder to clear.
func (r *Runner) guardedHost(ctx context.Context, set Set, command string, w io.Writer) (string, bool) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	hit := make(chan disk.Space, 1)
	end := r.cfg.Disk.Watch(cctx, func(s disk.Space) {
		hit <- s
		cancel()
	})
	var rec *checkproc.Recorder
	if r.cfg.Groups != nil {
		rec = &checkproc.Recorder{Groups: r.cfg.Groups, RunID: r.cfg.RunID, Log: r.cfg.Log}
	}
	out, passed := runHost(cctx, set.Dir, set.Env, command, set.Timeout, w, rec)
	end()
	select {
	case s := <-hit:
		return tail(fmt.Sprintf("stopped: the check was filling the disk (%s left on the host, %s)\n%s",
			disk.FormatGB(s.HostFree), dockerLeft(s), out)), false
	default:
		return out, passed
	}
}

func dockerLeft(s disk.Space) string {
	if !s.Docker {
		return "Docker not read"
	}
	return disk.FormatGB(s.DockerFree) + " in Docker"
}

// stack is the conductor's last record of the ticket's stack, which must be
// up with a check runner.
func (r *Runner) stack(ctx context.Context, key string) (sandbox.StackStatus, error) {
	evs, err := r.st.ListSubjectEvents(ctx, r.cfg.RunID, key, sandbox.EventStack)
	if err != nil {
		return sandbox.StackStatus{}, fmt.Errorf("read %s's stack: %w", key, err)
	}
	if len(evs) == 0 {
		return sandbox.StackStatus{}, fmt.Errorf("ticket %s has no stack", key)
	}
	var st sandbox.StackStatus
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &st); err != nil {
		return sandbox.StackStatus{}, fmt.Errorf("read %s's stack: %w", key, err)
	}
	if st.Health != sandbox.HealthHealthy || !st.InStack {
		return sandbox.StackStatus{}, fmt.Errorf("ticket %s's stack is not up with a check runner", key)
	}
	return st, nil
}

// deliver sends the result to the asker's inbox unless they take it within
// the grace period, as a builder whose session ended cannot.
func (r *Runner) deliver(ctx context.Context, key string, q Request, res Result) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(r.cfg.Grace):
	}
	var d Delivered
	took, err := find(ctx, r.st, r.cfg.RunID, key, EventDelivered, res.Request, &d)
	if err != nil || took || q.Agent == "" {
		return
	}
	verdict := map[bool]string{true: "passed", false: "failed"}[res.Passed]
	body := fmt.Sprintf("Your run_check of %s finished after you stopped waiting for it: %s %s.\n\n%s", res.Name, res.Name, verdict, res.Output)
	if _, err := r.st.SendMessage(ctx, store.Message{RunID: r.cfg.RunID, From: From, To: q.Agent, Kind: store.KindInfo, Body: body}); err != nil {
		r.cfg.Log.Warn("send a check's result", "ticket", key, "to", q.Agent, "err", err)
	}
}

// record appends one event about the ticket; one that cannot be written is
// logged, as the check goes on regardless.
func (r *Runner) record(ctx context.Context, key, kind string, v any) {
	b, err := json.Marshal(v)
	if err == nil {
		_, err = r.st.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: r.cfg.RunID, Kind: kind, Subject: key, Body: string(b)})
	}
	if err != nil {
		r.cfg.Log.Warn("record check event", "ticket", key, "kind", kind, "err", err)
	}
}
