// Package claudecli is afm's runtime adapter for the Claude Code CLI. It runs
// each agent turn as a headless `claude -p` process on the operator's own
// install and login, in the ticket's worktree, under a time cap.
//
// afm never reads, copies or forwards credentials: the CLI finds its own login
// as it does for the operator, and afm only reads what the CLI prints.
package claudecli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/safeenv"
)

// The runner's errors are the runtime's, so the conductor acts on them
// without knowing this runtime ran the turn.
var (
	// ErrAuth means the CLI is not logged in, or lost its login. Nothing else
	// can succeed, so the runner stops every agent and refuses new turns.
	ErrAuth = runtime.ErrAuth
	// ErrTimeCap means a turn ran past its time cap and was killed. The
	// session id is still returned so the agent can be resumed.
	ErrTimeCap = runtime.ErrTimeCap
	// ErrUsageCap means plan usage is over the threshold, or the plan refused
	// the turn. New agents are not started until the usage window resets.
	ErrUsageCap = runtime.ErrUsageCap
)

// Config sets how agents are run. TimeCap and UsageMax are required.
type Config struct {
	Bin       string        // the CLI to run; default "claude"
	Model     string        // passed as --model when set
	ExtraArgs []string      // further flags, such as --permission-mode or --settings
	TimeCap   time.Duration // longest one turn may run
	UsageMax  float64       // highest plan usage (0 to 1) at which new agents start
	Env       []string      // base environment; default the process's own
	// Rules are added after every turn's brief, when it has one: the
	// organisation's rules from its pack, which every agent follows.
	Rules string
	// PluginDirs are passed to every turn with --plugin-dir.
	PluginDirs []string
}

// Runner starts and resumes agents. It is safe for concurrent use, and holds
// state for one afm run: an auth failure halts it for good.
type Runner struct {
	cfg     Config
	timeCap atomic.Int64 // cfg.TimeCap as a run's settings last set it

	mu     sync.Mutex
	halted bool
	usage  usageWindows
	probe  Probe // the last /usage probe
	live   map[int]*liveTurn
	nextID int
}

// liveTurn is a turn under way: how to stop it, whose it is, and its
// process group once its process has started.
type liveTurn struct {
	cancel context.CancelFunc
	agent  runtime.Agent
	pgid   int
}

// LiveTurn is a turn whose process is running: whose it is, and its process
// group, which holds whatever the agent started too.
type LiveTurn struct {
	Agent runtime.Agent
	PGID  int
}

// New checks cfg and returns a runner.
func New(cfg Config) (*Runner, error) {
	if cfg.TimeCap <= 0 {
		return nil, errors.New("claudecli: a time cap is required")
	}
	if cfg.UsageMax <= 0 || cfg.UsageMax > 1 {
		return nil, fmt.Errorf("claudecli: usage threshold %v must be above 0 and at most 1", cfg.UsageMax)
	}
	if cfg.Bin == "" {
		cfg.Bin = "claude"
	}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	r := &Runner{cfg: cfg, usage: usageWindows{}, live: map[int]*liveTurn{}}
	r.timeCap.Store(int64(cfg.TimeCap))
	return r, nil
}

// SetTimeCap changes the longest a turn may run, from the next turn on.
func (r *Runner) SetTimeCap(d time.Duration) error {
	if d <= 0 {
		return fmt.Errorf("claudecli: a time cap of %s is not more than zero", d)
	}
	r.timeCap.Store(int64(d))
	return nil
}

// SetUsageMax changes the plan usage at which new agents start no more,
// from the next agent on.
func (r *Runner) SetUsageMax(u float64) error {
	if u <= 0 || u > 1 {
		return fmt.Errorf("claudecli: usage threshold %v must be above 0 and at most 1", u)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg.UsageMax = u
	return nil
}

// Request is one agent turn; Args are CLI flags for this turn only, after
// Config.ExtraArgs. The turn types are the runtime interface's, so callers
// can swap this runner for any runtime.
type Request = runtime.Request

// Result is what a turn produced.
type Result = runtime.Result

// Name is the runtime's name, as sessions record it.
func (r *Runner) Name() string { return "claude-cli" }

// Capabilities are what the bare runner offers: no hub, so no hooks. The
// Adapter adds them.
func (r *Runner) Capabilities() []runtime.Capability {
	return []runtime.Capability{runtime.Resume, runtime.StreamEvents}
}

// Start runs a new agent's first turn. It refuses when usage is over the
// threshold, so nothing new starts.
func (r *Runner) Start(ctx context.Context, req Request) (Result, error) {
	return r.run(ctx, req, false, nil)
}

// Resume runs the next turn of an existing session in the same directory.
// Work already under way may finish its turns over the usage threshold.
func (r *Runner) Resume(ctx context.Context, req Request) (Result, error) {
	if req.SessionID == "" {
		return Result{}, errors.New("resume: a session id is required")
	}
	return r.run(ctx, req, true, nil)
}

func (r *Runner) args(req Request, resume bool) []string {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if resume {
		args = append(args, "--resume", req.SessionID)
	}
	if r.cfg.Model != "" {
		args = append(args, "--model", r.cfg.Model)
	}
	if req.Brief != "" {
		brief := req.Brief
		if r.cfg.Rules != "" {
			brief += "\n\n" + r.cfg.Rules
		}
		args = append(args, "--append-system-prompt", brief)
	}
	for _, d := range r.cfg.PluginDirs {
		args = append(args, "--plugin-dir", d)
	}
	args = append(args, r.cfg.ExtraArgs...)
	return append(args, req.Args...)
}

// run runs one turn. env is added to the agent's environment for this turn
// only.
func (r *Runner) run(ctx context.Context, req Request, resume bool, env []string) (Result, error) {
	// The cap counts the turn's own time only: a wait on a check afm runs
	// pauses it, so the clock, not a context deadline, ends it.
	runCtx, cancelCause := context.WithCancelCause(ctx)
	cancel := func() { cancelCause(context.Canceled) }
	defer cancel()
	clock := startClock(time.Duration(r.timeCap.Load()), func() { cancelCause(context.DeadlineExceeded) })
	defer clock.stop()
	id, err := r.admit(resume, cancel, cmp.Or(req.Owner, req.Agent))
	if err != nil {
		return Result{}, err
	}
	defer r.release(id)

	// The prompt goes on stdin, so it cannot be mistaken for a flag and the
	// CLI does not wait for input it will never get.
	//nolint:gosec // G204: running the configured CLI with afm's own flags is the point.
	cmd := exec.CommandContext(runCtx, r.cfg.Bin, r.args(req, resume)...)
	cmd.Dir = req.Dir
	cmd.Env = append(append(safeenv.Without(r.cfg.Env), safeenv.Without(req.Env)...), env...)
	cmd.Stdin = strings.NewReader(req.Prompt)
	stderr := &tail{max: 4096}
	cmd.Stderr = stderr
	// Own process group, so the time cap kills whatever the agent started too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("start agent: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start agent: %w", err)
	}
	r.started(id, cmd.Process.Pid)
	if req.OnStart != nil {
		req.OnStart(cmd.Process.Pid)
	}
	out := readStream(stdout, req.OnEvent, clock)
	waitErr := cmd.Wait()
	r.observe(out)
	return r.judge(ctx, runCtx, clock, out, waitErr, stderr.String())
}

// admit checks the run may go ahead and registers its cancel func, under one
// lock so an auth failure cannot slip between the check and the start.
func (r *Runner) admit(resume bool, cancel context.CancelFunc, a runtime.Agent) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halted {
		return 0, fmt.Errorf("run halted after an earlier failure: %w", ErrAuth)
	}
	if u, _ := r.planUsage(time.Now()); !resume && u >= r.cfg.UsageMax {
		return 0, fmt.Errorf("plan usage %.0f%% is at or over %.0f%%: %w", u*100, r.cfg.UsageMax*100, ErrUsageCap)
	}
	r.nextID++
	r.live[r.nextID] = &liveTurn{cancel: cancel, agent: a}
	return r.nextID, nil
}

// started records a turn's process group, which is its process's ID since
// the process leads its own group.
func (r *Runner) started(id, pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.live[id]; ok {
		t.pgid = pid
	}
}

// Live lists the turns whose process is running now, in the order they
// started, so resource readings can find each agent's process group.
func (r *Runner) Live() []LiveTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []LiveTurn{}
	for _, id := range slices.Sorted(maps.Keys(r.live)) {
		if t := r.live[id]; t.pgid > 0 {
			out = append(out, LiveTurn{Agent: t.agent, PGID: t.pgid})
		}
	}
	return out
}

// PlanUsage is plan usage as the turns so far and the last /usage probe
// reported it: the highest window not yet reset, and the highest seven-day
// window. The probe's weekly figure counts in both when it was read, and
// the higher of it and the turns' wins. Both are 0 while neither has
// reported.
func (r *Runner) PlanUsage() (current, weekly float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.planUsage(time.Now())
}

// planUsage is PlanUsage with r.mu held.
func (r *Runner) planUsage(now time.Time) (current, weekly float64) {
	current, weekly = r.usage.current(now), r.usage.weekly(now)
	if r.probe.Known {
		current, weekly = max(current, r.probe.Weekly), max(weekly, r.probe.Weekly)
	}
	return current, weekly
}

// UsageWindows is every plan usage window the turns so far reported, reset
// or not, by name. It is empty until a turn reports.
func (r *Runner) UsageWindows() []UsageWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.usage.list()
}

func (r *Runner) release(id int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.live, id)
}

// halt stops every live agent and refuses new turns.
func (r *Runner) halt() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.halted = true
	for _, t := range r.live {
		t.cancel()
	}
}

func (r *Runner) isHalted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.halted
}

func (r *Runner) observe(out streamOutcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usage.merge(out.windows)
	if out.rejected {
		r.usage.reject(time.Now())
	}
}

// judge turns what the process did into a result or an error, most serious
// cause first.
func (r *Runner) judge(ctx, runCtx context.Context, clock *turnClock, out streamOutcome, waitErr error, stderr string) (Result, error) {
	res := Result{SessionID: out.sessionID, Text: out.text, Usage: out.windows.highest(), Tokens: out.tokens}
	switch {
	case out.authFailed:
		r.halt()
		return res, fmt.Errorf("agent: %s: %w", out.text, ErrAuth)
	case ctx.Err() != nil:
		return res, runtime.Interrupted(fmt.Errorf("agent stopped: %w", ctx.Err()))
	case r.isHalted():
		return res, fmt.Errorf("agent stopped: another agent hit an auth failure: %w", ErrAuth)
	case errors.Is(context.Cause(runCtx), context.DeadlineExceeded):
		return res, fmt.Errorf("%s: %w", clock.killed(), ErrTimeCap)
	case out.rejected:
		return res, fmt.Errorf("agent: %s: %w", out.text, ErrUsageCap)
	case !out.gotResult:
		return res, runtime.Interrupted(fmt.Errorf("agent exited without a result: %w: %s", waitErr, stderr))
	case out.isError:
		return res, fmt.Errorf("agent failed: %s", out.text)
	case waitErr != nil:
		return res, fmt.Errorf("agent exited badly after a result: %w: %s", waitErr, stderr)
	}
	res.Report = ParseReport(out.text)
	return res, nil
}
