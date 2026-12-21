package runtime

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/procs"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// BuilderStartGrace is how long a builder's record may name no process
// and still count as running: the runtime names it as the CLI starts, in
// seconds, so a record past this never started or its afm lost it.
const BuilderStartGrace = 5 * time.Minute

// Processes says whether a process runs in a directory. procs.InDir on
// this system is one.
type Processes interface {
	InDir(ctx context.Context, pid int, dir string) (bool, error)
}

// systemProcs is Processes on this system's processes.
type systemProcs struct{}

func (systemProcs) InDir(ctx context.Context, pid int, dir string) (bool, error) {
	return procs.InDir(ctx, pid, dir) //nolint:wrapcheck // procs errors say what failed
}

// BuilderRuns reports whether afm can confirm b runs: its
// process runs in its worktree or, before the runtime has named one, the
// afm that took it still runs and took it less than BuilderStartGrace ago.
// A record whose process is gone, as one an ended session left, does not
// run whatever it says. One whose process afm cannot read counts as
// running, with the error, since afm cannot say it ended.
func BuilderRuns(ctx context.Context, ps Processes, b store.Builder) (bool, error) {
	if b.PID <= 0 {
		return conductorAlive(b.Conductor) && time.Since(b.StartedAt) < BuilderStartGrace, nil
	}
	live, err := ps.InDir(ctx, b.PID, b.Dir)
	if err != nil {
		return true, fmt.Errorf("tell whether the builder of %s still runs: %w", b.TicketKey, err)
	}
	return live, nil
}

// conductorAlive reports whether the afm process pid runs: this one, or
// another the system still has.
func conductorAlive(pid int) bool {
	if pid == os.Getpid() {
		return true
	}
	return pid > 0 && syscall.Kill(pid, 0) == nil
}
