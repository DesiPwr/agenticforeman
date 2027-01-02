// Package worker runs a machine as a worker of a conductor. It
// pulls: while it has a free slot it asks the conductor for work, and
// builds each ticket it is granted in a worktree of its own, with its own
// Claude login and GitHub access, reporting every step back. It never
// listens on a port and keeps no record the conductor does not hold.
package worker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// Info is what a background task of the loop is given: the machine, its
// conductor and the client that reaches it, the pack it was started with,
// and how many of its slots are busy now.
type Info struct {
	Machine   string
	Conductor string
	Client    *Client
	Pack      string
	Busy      func() int
}

// Background is a task started with the loop and stopped with it, such as
// resource reports, check-ins or self-updates: each part that
// runs beside the loop registers one.
type Background interface {
	Name() string
	Start(ctx context.Context, w Info) (stop func())
}

// HubCommand is how an agent's hub is started on this machine: the
// command, its arguments and its environment, for the agent of role on
// the ticket held under lease.
type HubCommand func(lease, role string) (command string, args []string, env map[string]string)

// Config is one worker machine. Slots is how many tickets it builds at
// once (default 1); Poll how often it asks for work (default 5s); Home
// where its worktrees go; Pack its own copy of the conductor's pack, where
// a stack's Compose files kept in the pack are opened. Runtime
// runs its agents; Hub starts each one's hub. Enrich adds to each work
// request, and the loop asks only while every MayAsk says so.
type Config struct {
	Machine    string
	Conductor  string
	Client     *Client
	Home       string
	Slots      int
	Repos      []string
	Connectors []string
	Poll       time.Duration
	Pack       string
	Runtime    runtime.Runtime
	Hub        HubCommand
	// Hooks give the agents afm's hooks and the operator's MCP servers; its
	// Command is required, as no agent runs without afm's hooks.
	Hooks Hooks
	// Docker runs a ticket's stack when its repo has one; nil is the
	// docker CLI.
	Docker sandbox.Docker
	// MaxTurns bounds a builder's turns on one ticket (default 6).
	MaxTurns   int
	Background []Background
	// Before, when set, readies a build's worktree before its builder's
	// first turn: it gives what to add to that turn's prompt, and what to
	// finish once the turn ends, nil for nothing.
	Before func(ctx context.Context, dir string, g workerproto.WorkGrant) (note string, after func(context.Context) error, err error)
	// Args, when set, are the flags each of a grant's agents runs with; an
	// error refuses the grant before any agent runs.
	Args func(g workerproto.WorkGrant) (AgentArgs, error)
	// MayPublish, when set, is asked before every push of a ticket's branch.
	MayPublish func(ctx context.Context, lease string) error
	// Discard removes a ticket's folder once its work ended done. Work
	// that ended any other way stays, as it may hold commits not pushed.
	Discard bool
	Enrich  []func(ctx context.Context, r *workerproto.WorkRequest)
	MayAsk  []func(ctx context.Context) (ok bool, why string)
	Log     *slog.Logger
}

// AgentArgs are the flags of a ticket's builder, QA and reviewer.
type AgentArgs struct{ Builder, QA, Reviewer []string }

// RunGrant does one grant's work and says how it ended, for a caller that
// asks for work and reports the result itself, as a connected worker does.
// It needs cfg's Machine, Client, Home, Runtime, Hub and Hooks.
func RunGrant(ctx context.Context, cfg Config, g workerproto.WorkGrant) workerproto.Result {
	w := newWorker(cfg)
	res, lost := w.work(ctx, g)
	if lost != nil {
		return workerproto.Result{Lease: g.Lease, Ticket: g.Ticket.Key, Branch: g.Plan.Branch,
			Outcome: workerproto.OutcomeFailed, Why: lost.Error()}
	}
	return res
}

// newWorker is a worker on cfg, its unset settings defaulted.
func newWorker(cfg Config) *Worker {
	cfg.Slots = max(cfg.Slots, 1)
	cfg.Poll = cmp.Or(cfg.Poll, 5*time.Second)
	cfg.MaxTurns = cmp.Or(cfg.MaxTurns, 6)
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Worker{cfg: cfg, c: cfg.Client, log: cfg.Log.With("machine", cfg.Machine)}
}

// Worker is one running worker loop.
type Worker struct {
	cfg Config
	c   *Client
	log *slog.Logger

	mu      sync.Mutex
	busy    int
	held    string // why the loop last did not ask, logged once per change
	working sync.WaitGroup
}

// Run asks for work and builds what it is granted until ctx ends, then
// waits for the work it holds to stop. A conductor that refuses the
// machine ends it with an error wrapping ErrRefused.
func Run(ctx context.Context, cfg Config) error {
	switch {
	case cfg.Machine == "" || cfg.Conductor == "" || cfg.Client == nil:
		return errors.New("worker: a machine, its conductor and a client are required")
	case cfg.Runtime == nil || cfg.Hub == nil || cfg.Home == "":
		return errors.New("worker: a runtime, a hub command and a home are required")
	case cfg.Hooks.Command == nil:
		return errors.New("worker: a hook command is required, as no agent runs without afm's hooks")
	}
	// A stack's Compose files in the pack are opened from the worktree, so
	// the pack is named absolutely.
	if cfg.Pack != "" {
		abs, err := filepath.Abs(cfg.Pack)
		if err != nil {
			return fmt.Errorf("worker: find the pack: %w", err)
		}
		cfg.Pack = abs
	}
	w := newWorker(cfg)
	cfg = w.cfg
	defer w.working.Wait()
	info := Info{Machine: cfg.Machine, Conductor: cfg.Conductor, Client: cfg.Client, Pack: cfg.Pack, Busy: w.Busy}
	for _, b := range cfg.Background {
		stop := b.Start(ctx, info)
		defer stop()
	}
	t := time.NewTicker(cfg.Poll)
	defer t.Stop()
	for {
		if err := w.ask(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Busy is how many of the machine's slots hold work.
func (w *Worker) Busy() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.busy
}

// ask asks for work when the machine has a free slot and may ask, and
// starts what it is granted. Only a refusal of the machine is an error;
// any other failure is logged and asked again next time.
func (w *Worker) ask(ctx context.Context) error {
	free := w.cfg.Slots - w.Busy()
	if free <= 0 || !w.mayAsk(ctx) {
		return nil
	}
	req := &workerproto.WorkRequest{Machine: w.cfg.Machine, Slots: free, Repos: w.cfg.Repos, Connectors: w.cfg.Connectors}
	for _, e := range w.cfg.Enrich {
		e(ctx, req)
	}
	g, err := w.c.Work(ctx, req)
	switch {
	case errors.Is(err, ErrRefused):
		return fmt.Errorf("worker %s: %w", w.cfg.Machine, err)
	case err != nil:
		if ctx.Err() == nil {
			w.log.Warn("ask the conductor for work", "err", err)
		}
		return nil
	case g == nil:
		return nil
	}
	w.mu.Lock()
	w.busy++
	w.mu.Unlock()
	w.working.Go(func() {
		defer func() {
			w.mu.Lock()
			w.busy--
			w.mu.Unlock()
		}()
		w.handle(ctx, *g)
	})
	return nil
}

// mayAsk is whether every MayAsk allows asking now, logging why not once
// each time the reason changes.
func (w *Worker) mayAsk(ctx context.Context) bool {
	why := ""
	for _, m := range w.cfg.MayAsk {
		if ok, reason := m(ctx); !ok {
			why = reason
			break
		}
	}
	w.mu.Lock()
	changed := why != w.held
	w.held = why
	w.mu.Unlock()
	if changed && why != "" {
		w.log.Info("not asking for work", "why", why)
	}
	return why == ""
}
