// Package checkproc runs a check's command on the host in a process group
// of its own and stops the whole group when the check ends, times out or is
// stopped, so nothing it started outlives it. Each running group is
// recorded, so a restart stops one an afm that ended without stopping it
// left behind.
package checkproc

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/procs"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// grace is how long a check's processes have to end once asked, before
// they are killed: long enough for a test runner to stop the server it
// started.
const grace = 5 * time.Second

// Groups records the process groups of running checks. *store.Store is one.
type Groups interface {
	AddCheckGroup(ctx context.Context, g store.CheckGroup) (store.CheckGroup, error)
	RemoveCheckGroup(ctx context.Context, pgid, conductor int) error
}

// Recorder records each check's group in Groups for run RunID while it
// runs. A nil Recorder records nothing; a nil Log logs nothing.
type Recorder struct {
	Groups Groups
	RunID  int64
	Log    *slog.Logger
}

// Run runs cmd in a process group of its own and returns what its Wait
// returned. When ctx ends the group is asked to end; once the command has
// ended, by itself or so, whatever is left in the group is stopped, as a
// server the check started in the background.
func Run(ctx context.Context, cmd *exec.Cmd, rec *Recorder) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	out, err := relayOutput(cmd)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		out.abandon()
		return err //nolint:wrapcheck // the caller reads it as the check's own error
	}
	out.started()
	pgid := cmd.Process.Pid
	g, recorded := rec.add(ctx, pgid, cmd.Dir)
	// The output goes through pipes afm holds, so Wait returns once the
	// script ends, even while a child it left running holds them open.
	err = cmd.Wait()
	// ctx may have ended: the group must be stopped regardless.
	stopCtx := context.WithoutCancel(ctx)
	serr := procs.Stop(stopCtx, pgid, grace)
	out.drain(cmd.WaitDelay)
	if serr != nil {
		// The record stays, so the next start tries again.
		rec.log().Error("could not stop what a check started", "pgid", pgid, "dir", cmd.Dir, "err", serr)
		return err //nolint:wrapcheck // as above
	}
	if recorded {
		rec.remove(stopCtx, g)
	}
	return err //nolint:wrapcheck // as above
}

func (r *Recorder) add(ctx context.Context, pgid int, dir string) (store.CheckGroup, bool) {
	if r == nil || r.Groups == nil {
		return store.CheckGroup{}, false
	}
	g, err := r.Groups.AddCheckGroup(context.WithoutCancel(ctx), store.CheckGroup{PGID: pgid, RunID: r.RunID, Dir: dir})
	if err != nil {
		r.log().Warn("record a check's process group", "pgid", pgid, "dir", dir, "err", err)
		return store.CheckGroup{}, false
	}
	return g, true
}

func (r *Recorder) remove(ctx context.Context, g store.CheckGroup) {
	if err := r.Groups.RemoveCheckGroup(ctx, g.PGID, g.Conductor); err != nil {
		r.log().Warn("forget a check's process group", "pgid", g.PGID, "err", err)
	}
}

func (r *Recorder) log() *slog.Logger {
	if r == nil || r.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Log
}

// Leftovers reads and forgets recorded check groups. *store.Store is one.
type Leftovers interface {
	ListCheckGroups(ctx context.Context) ([]store.CheckGroup, error)
	RemoveCheckGroup(ctx context.Context, pgid, conductor int) error
}

// StopLeftovers runs as afm starts or continues a run, before it runs any
// check. A group recorded by an afm process that has ended was left by an
// earlier start: if it still runs in its check's directory it is stopped
// and logged, so a later check never finds its port taken or its old
// server answering, and its record is forgotten. Groups of afm processes
// that run now, this one included, are left alone. A nil log logs nothing.
func StopLeftovers(ctx context.Context, st Leftovers, log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	all, err := st.ListCheckGroups(ctx)
	if err != nil {
		log.Warn("list check process groups", "err", err)
		return
	}
	for _, g := range all {
		if alive(g.Conductor) || !stopLeftover(ctx, g, log) {
			continue
		}
		if err := st.RemoveCheckGroup(ctx, g.PGID, g.Conductor); err != nil {
			log.Warn("forget a stopped check's process group", "pgid", g.PGID, "err", err)
		}
	}
}

// stopLeftover stops g if it still runs in its directory, and reports
// whether its record may be forgotten: not while it may still run.
func stopLeftover(ctx context.Context, g store.CheckGroup, log *slog.Logger) bool {
	live, err := procs.GroupInDir(ctx, g.PGID, g.Dir)
	if err != nil {
		log.Error("could not tell whether a check an earlier afm started still runs", "pgid", g.PGID, "dir", g.Dir, "err", err)
		return false
	}
	if !live {
		return true
	}
	if err := procs.Stop(ctx, g.PGID, grace); err != nil {
		log.Error("could not stop a check an earlier afm left running", "pgid", g.PGID, "dir", g.Dir, "err", err)
		return false
	}
	log.Warn("stopped a check an earlier afm left running", "pgid", g.PGID, "dir", g.Dir, "run", g.RunID, "since", g.StartedAt)
	return true
}

// alive reports whether the afm process pid runs: this one, or another the
// system still has.
func alive(pid int) bool {
	if pid == os.Getpid() {
		return true
	}
	return pid > 0 && syscall.Kill(pid, 0) == nil
}
