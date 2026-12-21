package sandbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// How a step of a try went. A step cut short by an interrupt is
// interrupted, not failed: it says nothing about the stack.
const (
	TryRunning     = "running"
	TryPassed      = "passed"
	TryFailed      = "failed"
	TryInterrupted = "interrupted"
)

// tryTitle names a try's throwaway branch.
const tryTitle = "stack try"

// TryStep is one step of a try, as it starts and as it ends. A failed step
// carries the end of its output; the step that failed the try also carries
// the service logs that matter.
type TryStep struct {
	Name   string        `json:"name"`
	Status string        `json:"status"`
	Took   time.Duration `json:"took,omitempty"`
	Output string        `json:"output,omitempty"`
	Logs   string        `json:"logs,omitempty"`
}

// TryOptions are the checks a try runs once its stack is up, in-stack ones
// first, and what it reports to. Check runs one plain check in the
// worktree, as the review gate does; Memory reads the stack's memory now,
// every MemoryEvery, for the peak. Step hears each step start and end.
type TryOptions struct {
	StackChecks  []string
	Checks       []string
	CheckTimeout time.Duration // zero means 30 minutes
	Keep         bool          // leave the worktree and stack for a person
	Check        func(ctx context.Context, dir string, env []string, command string, timeout time.Duration) (string, bool)
	Memory       func(ctx context.Context, project string) (int64, error)
	MemoryEvery  time.Duration // zero means two seconds
	Step         func(TryStep)
}

// TryResult is how a try went. Failed is the step that stopped it, or the
// first check that failed. Kept, with Keep, says how to reach and remove
// what was left.
type TryResult struct {
	Passed      bool       `json:"passed"`
	Interrupted bool       `json:"interrupted,omitempty"`
	Dir         string     `json:"dir"`
	Branch      string     `json:"branch"`
	Project     string     `json:"project,omitempty"`
	Steps       []TryStep  `json:"steps"`
	Failed      *TryStep   `json:"failed,omitempty"`
	PeakMemory  int64      `json:"peak_memory,omitempty"` // bytes, the most the stack's containers used at once
	Kept        *KeptStack `json:"kept,omitempty"`
}

// KeptStack is how a person reaches a kept try and removes it after.
type KeptStack struct {
	Reach  []string `json:"reach"`
	Remove []string `json:"remove"`
}

// Try brings up key's sandbox off the base as a run would, with the same
// stack code, runs its checks, and tears it all down, even when a step
// fails or ctx is cancelled. It pushes nothing; its branch is local and is
// deleted with the worktree. A Manager runs one try at a time and no
// tickets meanwhile, since the try watches the stack's steps through it.
func (m *Manager) Try(ctx context.Context, key string, o TryOptions) TryResult {
	t := &trial{m: m, o: o, res: TryResult{Dir: m.dir(key), Branch: m.cfg.Branch(key, tryTitle)}}
	m.observe = t.step
	defer func() { m.observe = nil }()

	sb := Sandbox{Key: key, Dir: t.res.Dir, Branch: t.res.Branch}
	err := m.timed(ctx, "worktree", func() (string, error) {
		made, err := m.worktree(ctx, key, m.cfg.Branch(key, tryTitle), false)
		if err == nil {
			sb = made
		}
		return "", err
	})
	if err == nil && m.cfg.Stack != nil {
		if sb, err = m.startStack(ctx, sb); err != nil && ctx.Err() == nil {
			t.withLogs(ctx, sb)
		}
	}
	t.res.Project, t.res.Branch = sb.Project, sb.Branch
	if err == nil {
		t.checks(ctx, sb)
	}
	t.res.Interrupted = ctx.Err() != nil
	t.res.Passed = t.res.Failed == nil && !t.res.Interrupted
	if o.Keep {
		t.res.Kept = m.kept(sb)
		return t.res
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	_ = m.timed(tctx, "teardown", func() (string, error) { return "", m.tearDown(tctx, sb) })
	return t.res
}

// trial is one try under way: what it has found so far.
type trial struct {
	m       *Manager
	o       TryOptions
	mu      sync.Mutex
	res     TryResult
	inCheck bool // past the stack: a failure no longer replaces Failed
}

// step records a step's end and passes every step on.
func (t *trial) step(s TryStep) {
	t.mu.Lock()
	if s.Status != TryRunning {
		t.res.Steps = append(t.res.Steps, s)
	}
	if s.Status == TryFailed && (!t.inCheck || t.res.Failed == nil) {
		failed := s
		t.res.Failed = &failed
	}
	t.mu.Unlock()
	if t.o.Step != nil {
		t.o.Step(s)
	}
}

// withLogs adds the service logs that matter to the failed step.
func (t *trial) withLogs(ctx context.Context, sb Sandbox) {
	logs := t.m.serviceLogs(ctx, sb)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.res.Failed != nil {
		t.res.Failed.Logs = logs
	}
}

// checks runs every in-stack check, then every plain one, while watching
// the stack's memory. An interrupt stops it before the next check.
func (t *trial) checks(ctx context.Context, sb Sandbox) {
	t.mu.Lock()
	t.inCheck = true
	t.mu.Unlock()
	stop := t.watchMemory(ctx, sb.Project)
	defer stop()
	timeout := cmp.Or(t.o.CheckTimeout, 30*time.Minute)
	if t.stackChecks(ctx, sb, timeout) {
		t.withLogs(ctx, sb)
	}
	t.plainChecks(ctx, sb, timeout)
}

// stackChecks runs each in-stack check and reports whether any failed.
func (t *trial) stackChecks(ctx context.Context, sb Sandbox, timeout time.Duration) bool {
	failed := false
	for _, c := range t.o.StackChecks {
		if ctx.Err() != nil {
			break
		}
		err := t.m.timed(ctx, "in-stack: "+c, func() (string, error) {
			rc, err := t.m.StackCheck(ctx, sb.Key, "in-stack: "+c, c, "try", timeout)
			if err == nil && !rc.Passed {
				err = fmt.Errorf("exit %d", rc.Exit)
			}
			return rc.Output, err
		})
		failed = failed || (err != nil && ctx.Err() == nil)
	}
	return failed
}

// plainChecks runs each plain check in the worktree, pointed at the try's
// own Compose project as a run's are.
func (t *trial) plainChecks(ctx context.Context, sb Sandbox, timeout time.Duration) {
	var env []string
	if sb.Project != "" {
		env = []string{"COMPOSE_PROJECT_NAME=" + sb.Project}
	}
	for _, c := range t.o.Checks {
		if ctx.Err() != nil {
			return
		}
		_ = t.m.timed(ctx, "check: "+c, func() (string, error) {
			if t.o.Check == nil {
				return "", errors.New("no way to run a plain check")
			}
			out, ok := t.o.Check(ctx, sb.Dir, env, c, timeout)
			if !ok {
				return out, errors.New("the check failed")
			}
			return out, nil
		})
	}
}

// watchMemory reads the stack's memory now and every MemoryEvery until the
// returned stop, which reads it once more, keeping the peak.
func (t *trial) watchMemory(ctx context.Context, project string) func() {
	if t.o.Memory == nil || project == "" {
		return func() {}
	}
	t.sample(ctx, project)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(cmp.Or(t.o.MemoryEvery, 2*time.Second))
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-tick.C:
				t.sample(ctx, project)
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
		t.sample(context.WithoutCancel(ctx), project)
	}
}

func (t *trial) sample(ctx context.Context, project string) {
	n, err := t.o.Memory(ctx, project)
	if err != nil {
		t.m.log.Warn("read a try's stack memory", "project", project, "err", err)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.res.PeakMemory = max(t.res.PeakMemory, n)
}

// timed runs one step, telling a try about it when one is watching. The
// step's output and error are its result's output when it fails.
func (m *Manager) timed(ctx context.Context, name string, fn func() (string, error)) error {
	if m.observe == nil {
		_, err := fn()
		return err
	}
	start := m.now()
	m.observe(TryStep{Name: name, Status: TryRunning})
	out, err := fn()
	s := TryStep{Name: name, Status: TryPassed, Took: m.now().Sub(start)}
	switch {
	case err != nil && ctx.Err() != nil:
		s.Status = TryInterrupted
	case err != nil:
		s.Status, s.Output = TryFailed, tail(strings.TrimSpace(out+"\n"+err.Error()))
	}
	m.observe(s)
	return err
}

// serviceLogs is the end of the logs of the services that are down or
// unhealthy, or of every service when none is.
func (m *Manager) serviceLogs(ctx context.Context, sb Sandbox) string {
	if sb.Project == "" {
		return ""
	}
	args := []string{"logs", "--no-color", "--tail", "50"}
	if out, err := m.compose(ctx, sb, "ps", "--all", "--format", "json"); err == nil {
		if entries, err := decodePS(strings.TrimSpace(out)); err == nil {
			for _, e := range entries {
				if e.State != "running" || e.Health == "unhealthy" {
					args = append(args, e.Service)
				}
			}
		}
	}
	out, err := m.compose(ctx, sb, args...)
	if err != nil {
		return tail(strings.TrimSpace(out + "\nreading the logs failed: " + err.Error()))
	}
	return tail(out)
}

// tearDown removes the stack with its volumes, the worktree, and the local
// branch, whichever of them exist.
func (m *Manager) tearDown(ctx context.Context, sb Sandbox) error {
	var errs []error
	if m.cfg.Stack != nil {
		sb.Project = m.project(sb.Key)
		errs = append(errs, m.removeStack(ctx, sb))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	errs = append(errs, m.removeWorktree(ctx, sb))
	if m.branchExists(ctx, sb.Branch) {
		errs = append(errs, m.deleteBranch(ctx, sb))
	}
	return errors.Join(errs...)
}

// kept says how to reach what a kept try left and how to remove it.
func (m *Manager) kept(sb Sandbox) *KeptStack {
	k := &KeptStack{Reach: []string{"worktree: " + sb.Dir}}
	if sb.Project != "" {
		compose := fmt.Sprintf("docker compose -p %s -f %s --project-directory %s", sb.Project,
			shellQuote(m.composeFile(sb.Project)), shellQuote(sb.Dir))
		for _, ep := range sb.Services {
			k.Reach = append(k.Reach, fmt.Sprintf("%s port %d: %s", ep.Service, ep.Port, ep.Host))
		}
		if sb.InStack {
			k.Reach = append(k.Reach, "a shell inside the stack, in the worktree: "+compose+" --profile "+checkService+" run --rm "+checkService+" sh")
		}
		k.Reach = append(k.Reach, "its logs: "+compose+" logs")
		k.Remove = append(k.Remove, compose+" down --volumes --remove-orphans", "rm "+shellQuote(m.composeFile(sb.Project)))
	}
	k.Remove = append(k.Remove,
		fmt.Sprintf("git -C %s worktree remove --force %s", shellQuote(m.cfg.Repo), shellQuote(sb.Dir)),
		fmt.Sprintf("git -C %s branch -D %s", shellQuote(m.cfg.Repo), shellQuote(sb.Branch)))
	return k
}

// shellQuote quotes s for sh when it holds anything but plain path
// characters.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
