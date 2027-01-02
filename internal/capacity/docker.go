package capacity

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/resources"
)

// CheckDocker is the check that a ticket's stack fits in what Docker has
// left. Docker on a Mac runs in a VM capped below the Mac's memory, so the
// Mac's free memory says nothing of it.
const CheckDocker = "docker"

// DefaultDockerMargin is what a new stack must leave free in Docker's
// memory, for the containers' own spikes between readings.
const DefaultDockerMargin = 512 << 20

// DockerMemory is Docker's memory: its limit, and what every running
// container uses now.
type DockerMemory struct {
	Total int64
	Used  int64
	// Checks are what the running in-stack checks use of Used.
	Checks []RunningMemory
}

// DockerReader reads Docker's memory. A run with no stack has none.
type DockerReader interface {
	ReadDocker(ctx context.Context) (DockerMemory, error)
}

// stackNeed is what one ticket's stack is expected to take at its peak: the
// stated or measured need, else what any sandbox is expected to take.
func (l Limits) stackNeed() int64 {
	if l.StackMemory > 0 {
		return l.StackMemory
	}
	return l.SandboxMemory
}

// checkDocker checks that one more stack, and those started since d was
// read, fit in Docker's memory with the margin to spare.
func (l Limits) checkDocker(d DockerMemory, starting int) Verdict {
	need := l.stackNeed()
	after := d.Total - d.Used - int64(starting+1)*need
	if after >= l.DockerMargin {
		return Verdict{}
	}
	return Verdict{Check: CheckDocker, Reason: fmt.Sprintf(
		"Docker would have %s left after this ticket's stack (it needs %s), under the margin of %s; containers use %s of %s",
		resources.FormatBytes(max(after, 0)), resources.FormatBytes(need), resources.FormatBytes(l.DockerMargin),
		resources.FormatBytes(d.Used), resources.FormatBytes(d.Total))}
}

// readDocker reads Docker for a check, with the stack's need raised to its
// measured peak when that is larger. Without a Docker reader, Docker is
// not checked.
func (g *Gate) readDocker(ctx context.Context, l *Limits, r *Reading) error {
	if g.Docker == nil {
		return nil
	}
	if g.StackPeak != nil {
		l.StackMemory = max(l.StackMemory, g.StackPeak(ctx))
	}
	d, err := g.Docker.ReadDocker(ctx)
	if err != nil {
		return fmt.Errorf("could not read Docker's memory: %w", err)
	}
	r.Docker = &d
	return nil
}
