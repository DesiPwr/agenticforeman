package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/procs"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// WaitBuilderRunning is why a ticket waits while a builder it already has
// runs, as another run's of this afm can.
const WaitBuilderRunning = "waits for the builder it already has running to end"

// strayGrace is how long a stray builder has to end once asked, before it
// is killed.
const strayGrace = 10 * time.Second

// Builders are the builders the store records running, one per ticket at
// most. *store.Store is one.
type Builders interface {
	ListBuilders(ctx context.Context) ([]store.Builder, error)
	GetBuilder(ctx context.Context, ticket string) (store.Builder, error)
	ReleaseBuilder(ctx context.Context, ticket, holder string) error
}

// Procs finds and stops the processes builders run in (see package procs).
type Procs interface {
	InDir(ctx context.Context, pid int, dir string) (bool, error)
	Stop(ctx context.Context, pgid int, grace time.Duration) error
}

// systemProcs is Procs on this system's processes.
type systemProcs struct{}

func (systemProcs) InDir(ctx context.Context, pid int, dir string) (bool, error) {
	return procs.InDir(ctx, pid, dir) //nolint:wrapcheck // procs errors say what failed
}

func (systemProcs) Stop(ctx context.Context, pgid int, grace time.Duration) error {
	return procs.Stop(ctx, pgid, grace) //nolint:wrapcheck // as above
}

// procs is the Procs the scheduler uses.
func (s *Scheduler) procs() Procs {
	if s.d.Procs == nil {
		return systemProcs{}
	}
	return s.d.Procs
}

// stopStrayBuilders runs as the run starts or continues, before any builder
// does. A builder recorded for this run, or by an afm process that has
// ended, was left by an earlier start: one whose process still runs in its
// worktree is stopped first and logged, so the ticket never has two
// builders, and its record is freed so the ticket can build again. Builders
// of other runs this afm runs now are left alone.
func (s *Scheduler) stopStrayBuilders(ctx context.Context) {
	if s.d.Builders == nil {
		return
	}
	all, err := s.d.Builders.ListBuilders(ctx)
	if err != nil {
		s.log.Warn("list running builders", "err", err)
		return
	}
	for _, b := range all {
		if b.RunID != s.cfg.RunID && conductorAlive(b.Conductor) {
			continue
		}
		if !s.stopStray(ctx, b) {
			continue
		}
		if err := s.d.Builders.ReleaseBuilder(ctx, b.TicketKey, b.Holder); err != nil {
			s.log.Warn("free a stray builder's record", "ticket", b.TicketKey, "err", err)
		}
	}
}

// stopStray stops b's process if it still runs in b's worktree, and reports
// whether its record may be freed: not while a process that could be it
// still runs.
func (s *Scheduler) stopStray(ctx context.Context, b store.Builder) bool {
	live, err := s.procs().InDir(ctx, b.PID, b.Dir)
	if err != nil {
		s.log.Error("could not tell whether a builder an earlier afm started still runs; its ticket waits", "ticket", b.TicketKey,
			"pid", b.PID, "dir", b.Dir, "session", b.Session, "err", err)
		return false
	}
	if !live {
		return true
	}
	if err := s.procs().Stop(ctx, b.PID, strayGrace); err != nil {
		s.log.Error("could not stop a stray builder; its ticket waits", "ticket", b.TicketKey, "pid", b.PID, "dir", b.Dir,
			"session", b.Session, "err", err)
		return false
	}
	s.log.Warn("stopped a stray builder an earlier afm left running in the worktree", "ticket", b.TicketKey,
		"pid", b.PID, "dir", b.Dir, "session", b.Session, "run", b.RunID)
	return true
}

// conductorAlive reports whether the afm process pid runs: this one, or
// another the system still has.
func conductorAlive(pid int) bool {
	if pid == os.Getpid() {
		return true
	}
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// builderBusy reports whether the ticket has a builder running already: a
// build of this run's, or one the store records, such as another run's. The
// scaler never assigns such a ticket another. A ticket waiting on a builder
// the store records keeps the run going until it ends (see finished), and
// each new reason it waits for is logged once.
func (s *Scheduler) builderBusy(ctx context.Context, l *loop, key string) (string, bool) {
	if l.inflight[key] {
		// The loop starts nothing for a ticket it is building, so this
		// is the backstop.
		s.log.Warn("not assigning a builder: the ticket has one running", "ticket", key, "reason", "this run is building it")
		return "this run is building it", true
	}
	why := s.recordedBuilder(ctx, l, key)
	if why == "" {
		delete(l.builderWaits, key)
		return "", false
	}
	if l.builderWaits[key] != why {
		l.builderWaits[key] = why
		s.log.Log(ctx, slog.LevelWarn, "not assigning a builder: the ticket has one running", "ticket", key, "reason", why)
	}
	return why, true
}

// hasBuilder reports whether the ticket has a builder running already (see
// builderBusy).
func (s *Scheduler) hasBuilder(ctx context.Context, l *loop, key string) bool {
	_, busy := s.builderBusy(ctx, l, key)
	return busy
}

// waitsForItsBuilder reports whether the ticket has a builder running
// already, recording one this run is not building as queued behind it.
func (s *Scheduler) waitsForItsBuilder(ctx context.Context, l *loop, key string) bool {
	if !s.hasBuilder(ctx, l, key) {
		return false
	}
	if !l.inflight[key] {
		s.markQueued(ctx, l, key, WaitBuilderRunning)
	}
	return true
}

// recordedBuilder is why the store says the ticket has a builder running,
// empty when it has none. A builder an earlier afm left that has since
// ended its turn runs no more, whatever its record says: it is freed and
// the ticket goes on (see endedTurn).
func (s *Scheduler) recordedBuilder(ctx context.Context, l *loop, key string) string {
	if s.d.Builders == nil {
		return ""
	}
	b, err := s.d.Builders.GetBuilder(ctx, key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ""
	case err != nil:
		return fmt.Sprintf("its running builder could not be read: %v", err)
	}
	if s.endedTurn(ctx, l, b) || s.staleBuilder(ctx, b) {
		return ""
	}
	return fmt.Sprintf("run %d has a builder running on it (session %q)", b.RunID, b.Session)
}

// staleBuilder reports whether b is a record afm cannot confirm runs (see
// runtime.BuilderRuns), as one whose session ended without freeing it, and
// frees it, logged as ignored, so the ticket goes on.
func (s *Scheduler) staleBuilder(ctx context.Context, b store.Builder) bool {
	runs, err := runtime.BuilderRuns(ctx, s.procs(), b)
	if err != nil {
		s.log.Warn("could not tell whether the ticket's recorded builder runs; it counts as running", "ticket", b.TicketKey,
			"session", b.Session, "err", err)
	}
	if runs {
		return false
	}
	if err := s.d.Builders.ReleaseBuilder(ctx, b.TicketKey, b.Holder); err != nil {
		s.log.Warn("free a builder record whose process is gone", "ticket", b.TicketKey, "err", err)
		return false
	}
	s.log.Warn("ignored a builder record afm cannot confirm runs: its process is gone", "ticket", b.TicketKey,
		"session", b.Session, "pid", b.PID, "dir", b.Dir, "run", b.RunID, "since", b.StartedAt)
	return true
}

// forgetBuilderWaits forgets the builder waits of tickets no longer ready,
// retried or open, as forgetRoomWaits does, so a ticket that left the run
// does not keep it going.
func (l *loop) forgetBuilderWaits(ready map[string]bool) {
	for key := range l.builderWaits {
		_, open := l.waiting[key]
		_, claim := l.claimWaits[key]
		_, request := l.requestWaits[key]
		if !ready[key] && l.retries[key] == nil && !open && !claim && !request {
			delete(l.builderWaits, key)
		}
	}
}
