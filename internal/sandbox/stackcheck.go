package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
)

// Events afm records about a ticket's stack, with the ticket as subject. A
// stack event's body is a StackStatus, a stack check's a CheckRun.
const (
	EventStack      = "stack"
	EventStackCheck = "stack_check"
)

// A stack's health, as its last stack event says.
const (
	HealthHealthy = "healthy" // up, past its health checks and setup
	HealthFailed  = "failed"  // failed its health check or setup twice
	HealthStopped = "stopped" // containers stopped, volumes kept
	HealthRemoved = "removed" // containers and volumes gone
)

// StackStatus is where a ticket's stack is and how it is. It is the
// conductor's record, so the hub runs an agent's in-stack test from it and
// from nothing the agent says: the compose file, the worktree and the
// one-test command are afm's.
type StackStatus struct {
	Project     string        `json:"project"`
	Health      string        `json:"health"`
	Reason      string        `json:"reason,omitempty"`
	Dir         string        `json:"dir,omitempty"`
	ComposeFile string        `json:"compose_file,omitempty"`
	InStack     bool          `json:"in_stack,omitempty"`     // the stack has a check runner
	TestCommand string        `json:"test_command,omitempty"` // the in-stack one-test template
	Timeout     time.Duration `json:"timeout,omitempty"`      // longest one in-stack test may run
	// RunnerImage is the run's check-runner image as the run names it, so a
	// check can pin the stack to it again when its pinned image is gone.
	RunnerImage string `json:"runner_image,omitempty"`
}

// CheckRun is one command run inside a ticket's stack: a run's in-stack
// check, or one test an agent asked for. By is who ran it: the gate, or
// the agent's role. Exit is the command's exit status, -1 when docker
// could not say.
type CheckRun struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	By      string        `json:"by"`
	Passed  bool          `json:"passed"`
	Exit    int           `json:"exit"`
	Output  string        `json:"output"`
	Took    time.Duration `json:"took"`
	At      time.Time     `json:"at"`
	// ImageChanged, when set, says the stack's pinned runner image was gone
	// and the check ran on the image the runner's tag names now.
	ImageChanged string `json:"image_changed,omitempty"`
	// TimedOut says afm stopped the check at its time limit; Killed that
	// a signal ended the docker CLI running it. Either is the build host's
	// doing, not the check's tests.
	TimedOut bool `json:"timed_out,omitempty"`
	Killed   bool `json:"killed,omitempty"`
	// Cores and CoresPeak are the cores the check's container kept busy on
	// average and at its peak, and MemoryPeak its memory peak in bytes, as
	// docker stats read them while it ran; all zero when none could be
	// read.
	Cores      float64 `json:"cores,omitempty"`
	CoresPeak  float64 `json:"cores_peak,omitempty"`
	MemoryPeak int64   `json:"memory_peak,omitempty"`
}

const outputTail = 8 << 10

// RunCheck runs command in the stack's check runner, under the timeout, and
// returns its output and exit status as the check's. A check that times out,
// or whose ctx ends first, as when afm stops, has its container removed,
// since killing the docker CLI leaves it running; the stack's
// services are left up for a continued run. The container carries this
// process's ID, so an afm started after a crash finds it.
func RunCheck(ctx context.Context, d Docker, st StackStatus, name, command string, timeout time.Duration, now func() time.Time) CheckRun {
	return runCheck(ctx, d, st, name, command, timeout, now, measureEvery)
}

// runCheck is RunCheck reading the check's container every interval, so
// the check queue learns what it uses.
func runCheck(ctx context.Context, d Docker, st StackStatus, name, command string, timeout time.Duration, now func() time.Time,
	every time.Duration) CheckRun {
	start := now()
	rc := CheckRun{Name: name, Command: command, At: start, ImageChanged: repin(ctx, d, st)}
	container := fmt.Sprintf("%s-%s-%d", st.Project, checkService, start.UnixNano())
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	measured := measure(cctx, d, container, every)
	out, err := d.Run(cctx, st.Dir, "compose", "-p", st.Project, "-f", st.ComposeFile, "--project-directory", st.Dir,
		"--profile", checkService, "run", "--rm", "--no-deps", "-T", "--name", container,
		"--label", ownerLabel+"="+strconv.Itoa(os.Getpid()), checkService,
		"sh", "-c", "exec 2>&1; "+command)
	rc.Cores, rc.CoresPeak, rc.MemoryPeak = measured()
	rc.Took = now().Sub(start)
	rc.Output = tail(out)
	switch {
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		_ = removeContainer(ctx, d, container) // a container already gone is the aim
		rc.Exit, rc.TimedOut = -1, true
		rc.Output = tail(fmt.Sprintf("timed out after %v\n%s", timeout, out))
	case err != nil && cctx.Err() != nil:
		_ = removeContainer(ctx, d, container) // as above
		rc.Exit = -1
		rc.Output = tail(fmt.Sprintf("cancelled before it finished: %v\n%s", context.Cause(ctx), out))
	case err != nil:
		rc.Exit, rc.Killed = exitCode(err), signalled(ctx, err)
		rc.Output = tail(strings.TrimSpace(out + "\n" + err.Error()))
	default:
		rc.Passed = true
	}
	if rc.ImageChanged != "" {
		// Ahead of the tail, so a long output never cuts it.
		rc.Output = rc.ImageChanged + "\n" + rc.Output
	}
	return rc
}

// RunGuarded is RunCheck with g watching the disks while the check runs.
// When either falls under g's floor, the check is stopped and its stack
// removed with its volumes; stopped then says so, and how much the stack
// held, and is the check's output too. Otherwise stopped is empty.
func RunGuarded(ctx context.Context, d Docker, st StackStatus, g *disk.Guard, name, command string, timeout time.Duration,
	now func() time.Time) (CheckRun, string) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	hit := make(chan disk.Space, 1)
	end := g.Watch(cctx, func(s disk.Space) {
		hit <- s
		cancel()
	})
	rc := RunCheck(cctx, d, st, name, command, timeout, now)
	end()
	var before disk.Space
	select {
	case before = <-hit:
	default:
		return rc, ""
	}
	stopped := tearDown(ctx, d, st, g, before)
	rc.Passed, rc.Exit = false, -1
	rc.Output = tail(stopped + "\n" + rc.Output)
	return rc, stopped
}

// tearDown removes a stack that was filling the disk, with its volumes, and
// says what it held: the space its removal gave back.
func tearDown(ctx context.Context, d Docker, st StackStatus, g *disk.Guard, before disk.Space) string {
	ctx = context.WithoutCancel(ctx)
	_, err := d.Run(ctx, st.Dir, "compose", "-p", st.Project, "-f", st.ComposeFile, "--project-directory", st.Dir,
		"down", "--volumes", "--remove-orphans")
	held := "an unknown size"
	if after, rerr := g.Fresh(ctx); rerr == nil {
		freed := after.HostFree - before.HostFree
		if after.Docker && before.Docker {
			freed = after.DockerFree - before.DockerFree
		}
		held = disk.FormatGB(max(freed, 0))
	}
	msg := fmt.Sprintf("stopped: the check was filling the disk (%s used by its stack)", held)
	if err != nil {
		return msg + "; removing the stack failed: " + err.Error()
	}
	// The stack is gone, and a new one pins its image afresh.
	if err := unpin(ctx, d, st.Dir, st.Project); err != nil {
		msg += "; " + err.Error()
	}
	return msg
}

func exitCode(err error) int {
	var e interface{ ExitCode() int }
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// signalled reports whether a signal ended the docker CLI, which Go gives
// as exit code -1, while ctx still ran: a stopping run's own cancel is not
// the host's doing.
func signalled(ctx context.Context, err error) bool {
	var exit *exec.ExitError
	return ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == -1
}

func tail(s string) string { return tailN(s, outputTail) }

// tailN is s trimmed, cut to its last n bytes when longer, where the reason
// a command failed usually is.
func tailN(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "...\n" + s[len(s)-n:]
	}
	return s
}

// StackCheck runs one command in the ticket's stack and records the result.
// It waits first until both disks have room; a check that fills either to
// the floor is stopped and the stack removed, recorded with why. An error
// means it could not run: the run has no check runner, or ctx ended while
// it waited.
func (m *Manager) StackCheck(ctx context.Context, key, name, command, by string, timeout time.Duration) (CheckRun, error) {
	if m.cfg.Stack == nil || m.cfg.Stack.Runner == nil {
		return CheckRun{}, fmt.Errorf("sandbox %s: the run has no in-stack check runner", key)
	}
	if err := m.cfg.Disk.Wait(ctx, key); err != nil {
		return CheckRun{}, fmt.Errorf("sandbox %s: %w", key, err)
	}
	// The queue's wait comes before the check's timeout starts.
	done, err := Admit(ctx, m.cfg.Admit, key, name)
	if err != nil {
		return CheckRun{}, fmt.Errorf("sandbox %s: %w", key, err)
	}
	sb := Sandbox{Key: key, Project: m.project(key), Dir: m.dir(key)}
	rc, stopped := RunGuarded(ctx, m.docker, m.status(sb, HealthHealthy, ""), m.cfg.Disk, name, command, timeout, m.now)
	done(ctx, rc)
	rc.By = by
	m.record(ctx, key, EventStackCheck, rc)
	if stopped != "" {
		m.unforward(sb.Project)
		if err := os.Remove(m.composeFile(sb.Project)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.log.Warn("remove a stopped stack's compose file", "ticket", key, "err", err)
		}
		m.record(ctx, key, EventStack, m.status(sb, HealthRemoved, stopped))
	}
	return rc, nil
}

// SetAdmit has in-stack checks wait for a to admit them from now on. A run
// sets it once, before any ticket starts.
func (m *Manager) SetAdmit(a Admitter) { m.cfg.Admit = a }

// SetDisk has in-stack checks keep to g from now on. A run sets it once,
// before any ticket starts.
func (m *Manager) SetDisk(g *disk.Guard) { m.cfg.Disk = g }

// Healthy is sb's stack as this manager brought it up, with all a check in
// it needs: a worker writes it down for its agents' stack_test.
func (m *Manager) Healthy(sb Sandbox) StackStatus { return m.status(sb, HealthHealthy, "") }

// status is the stack event body for sb in the given health.
func (m *Manager) status(sb Sandbox, health, reason string) StackStatus {
	st := StackStatus{Project: sb.Project, Health: health, Reason: reason, Dir: sb.Dir, ComposeFile: m.composeFile(sb.Project)}
	if m.cfg.Stack != nil {
		st.InStack = m.cfg.Stack.Runner != nil
		st.TestCommand = m.cfg.Stack.TestCommand
		st.Timeout = m.cfg.Stack.CheckTimeout
		if r := m.cfg.Stack.Runner; r != nil {
			st.RunnerImage = r.Image
		}
	}
	return st
}

// record tells the run what happened to a ticket's stack, when the run
// listens. A record that cannot be written is logged, never a failure.
func (m *Manager) record(ctx context.Context, key, kind string, body any) {
	if m.cfg.Record == nil {
		return
	}
	b, err := json.Marshal(body)
	if err != nil {
		m.log.Warn("record stack event", "ticket", key, "kind", kind, "err", err)
		return
	}
	m.cfg.Record(context.WithoutCancel(ctx), key, kind, string(b))
}
