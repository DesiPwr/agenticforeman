package link

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Repo is a repo a worker serves: its name (owner/name), the remote it
// clones from with its owner's own access, and its stack's Compose file
// inside it, if it has one.
type Repo struct {
	Name   string
	Remote string
	Stack  string
}

// StackBuilder builds a repo's stack images ahead of time.
type StackBuilder interface {
	Build(ctx context.Context, dir, stack string) error
}

// Warmer prepares a worker while it has nothing to build: it clones each
// repo it serves (or fetches one cloned before) under Root and builds its
// stack's images, so the first ticket of a repo starts warm. Every is how
// often it checks for work (default five seconds); Rest how long it waits
// after a full round before the next (default an hour).
type Warmer struct {
	Root   string
	Repos  func() []Repo
	Stacks StackBuilder
	Every  time.Duration
	Rest   time.Duration
	Log    *slog.Logger

	running atomic.Bool
}

// Warm says whether a warm-up round is running.
func (w *Warmer) Warm() bool { return w.running.Load() }

// RunWhenIdle warms up whenever busy says the worker holds no ticket, and
// stops a round at once when one arrives, until ctx ends.
func (w *Warmer) RunWhenIdle(ctx context.Context, busy func() int) {
	every, rest := w.Every, w.Rest
	if every <= 0 {
		every = 5 * time.Second
	}
	if rest <= 0 {
		rest = time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var r round
	defer r.stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		switch {
		case busy() > 0:
			r.stop()
		case r.finished():
			last = time.Now()
		case !r.running() && (last.IsZero() || time.Since(last) >= rest):
			r.start(ctx, w)
		}
	}
}

// round is one warm-up round in the background.
type round struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *round) running() bool { return r.cancel != nil }

func (r *round) start(ctx context.Context, w *Warmer) {
	rctx, cancel := context.WithCancel(ctx)
	r.cancel, r.done = cancel, make(chan struct{})
	w.running.Store(true)
	go func(done chan struct{}) {
		defer close(done)
		defer w.running.Store(false)
		if err := w.Round(rctx); err != nil && rctx.Err() == nil {
			w.log().Warn("warm-up round failed", "err", err)
		}
	}(r.done)
}

// finished says whether a round ended on its own, forgetting it.
func (r *round) finished() bool {
	if r.cancel == nil {
		return false
	}
	select {
	case <-r.done:
		r.cancel()
		r.cancel = nil
		return true
	default:
		return false
	}
}

// stop ends a running round and waits for it.
func (r *round) stop() {
	if r.cancel == nil {
		return
	}
	r.cancel()
	<-r.done
	r.cancel = nil
}

func (w *Warmer) log() *slog.Logger {
	if w.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return w.Log
}

// Round clones or fetches every repo and builds each stack, stopping when
// ctx ends. One repo failing does not stop the others.
func (w *Warmer) Round(ctx context.Context) error {
	var errs []error
	for _, r := range w.Repos() {
		if ctx.Err() != nil {
			return ctx.Err() //nolint:wrapcheck // the round was stopped
		}
		if err := w.repo(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("warm up %s: %w", r.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (w *Warmer) repo(ctx context.Context, r Repo) error {
	if !filepath.IsLocal(r.Name) {
		return fmt.Errorf("repo name %q would leave the warm-up folder", r.Name)
	}
	dir := filepath.Join(w.Root, r.Name)
	if isClone(dir) {
		if err := gitRun(ctx, dir, "fetch", "--quiet", "origin"); err != nil {
			return err
		}
	} else if err := CloneInto(ctx, r.Remote, dir); err != nil {
		return err
	}
	if r.Stack == "" || w.Stacks == nil {
		return nil
	}
	if err := w.Stacks.Build(ctx, dir, r.Stack); err != nil {
		return fmt.Errorf("build its stack: %w", err)
	}
	return nil
}

// CloneInto makes dir a clone of remote unless it holds one already. The
// warmer and a ticket's build may clone the same repo at once, and a clone
// git gives up on deletes its folder under the other; so each clones into
// a folder of its own beside dir and renames it into place, and dir only
// ever holds a whole clone. The first rename wins; the others drop theirs.
func CloneInto(ctx context.Context, remote, dir string) error {
	if isClone(dir) {
		return nil
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return fmt.Errorf("make the warm-up folder: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+".clone-")
	if err != nil {
		return fmt.Errorf("make a folder to clone into: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := gitRun(ctx, "", "clone", "--quiet", remote, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil && !isClone(dir) {
		return fmt.Errorf("put the clone of %s in place: %w", remote, err)
	}
	return nil
}

// isClone says whether dir holds a clone. Only CloneInto's rename puts one
// there, so a .git there is a whole one.
func isClone(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// gitRun runs git in dir (none for the current folder).
func gitRun(ctx context.Context, dir string, args ...string) error {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput() //nolint:gosec // G204: git with afm's own arguments
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Compose builds a stack's images with Docker Compose.
type Compose struct {
	Docker string // default "docker"
}

// Build pulls and builds the images of the Compose file stack in dir.
func (c Compose) Build(ctx context.Context, dir, stack string) error {
	docker := c.Docker
	if docker == "" {
		docker = "docker"
	}
	for _, step := range [][]string{{"pull", "--ignore-buildable", "--quiet"}, {"build", "--quiet"}} {
		args := append([]string{"compose", "--project-directory", dir, "-f", filepath.Join(dir, stack)}, step...)
		out, err := exec.CommandContext(ctx, docker, args...).CombinedOutput() //nolint:gosec // G204: the worker's own Docker and stack
		if err != nil {
			return fmt.Errorf("docker compose %s: %w: %s", step[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
