package sandbox

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ownerLabel is on every in-stack check's container, naming the afm process
// that runs it. A container whose afm has ended is one nothing will read the
// result of, and only a stack's check containers carry it, so its services
// are never taken for leftovers.
const ownerLabel = "afm.check.owner"

// checkContainer names the container of a check started at start in a
// stack's Compose project.
func checkContainer(project string, start time.Time) string {
	return project + checkInfix + strconv.FormatInt(start.UnixNano(), 10)
}

const checkInfix = "-" + checkService + "-"

// CheckProject is the Compose project an in-stack check's container runs
// in, from the container's name, and false for any other container.
func CheckProject(container string) (string, bool) {
	i := strings.LastIndex(container, checkInfix)
	if i <= 0 {
		return "", false
	}
	if _, err := strconv.ParseInt(container[i+len(checkInfix):], 10, 64); err != nil {
		return "", false
	}
	return container[:i], true
}

// removeWait bounds removing one check's container, which runs after the
// check's own context ended.
const removeWait = 30 * time.Second

// StopLeftoverChecks stops and removes the in-stack check containers an afm
// that has ended left running, as a crash leaves them, and returns their
// names, each logged. Their memory would otherwise count against every
// ticket the check queue admits. Containers of an afm that still runs, this
// one included, are left alone. A nil log logs nothing.
func StopLeftoverChecks(ctx context.Context, d Docker, log *slog.Logger) []string {
	return stopLeftoverChecks(ctx, d, processAlive, log)
}

func stopLeftoverChecks(ctx context.Context, d Docker, alive func(int) bool, log *slog.Logger) []string {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	out, err := d.Run(ctx, "", "ps", "-a", "--filter", "label="+ownerLabel,
		"--format", "{{.Names}}\t{{.Label \""+ownerLabel+"\"}}")
	if err != nil {
		log.Warn("could not list in-stack check containers an earlier afm may have left running", "err", err)
		return nil
	}
	var stopped []string
	for line := range strings.Lines(out) {
		name, owner, _ := strings.Cut(strings.TrimSpace(line), "\t")
		pid, err := strconv.Atoi(owner)
		if name == "" || err != nil || alive(pid) {
			continue
		}
		if err := removeContainer(ctx, d, name); err != nil {
			log.Error("could not remove an in-stack check container an earlier afm left running", "container", name, "pid", pid, "err", err)
			continue
		}
		log.Warn("removed an in-stack check container an earlier afm left running", "container", name, "pid", pid)
		stopped = append(stopped, name)
	}
	return stopped
}

// removeContainer stops and removes one container, even once ctx has ended,
// as a check's own context has when it is cancelled.
func removeContainer(ctx context.Context, d Docker, name string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeWait)
	defer cancel()
	_, err := d.Run(rctx, "", "rm", "-f", name)
	return err //nolint:wrapcheck // the docker CLI's error names the command
}

// processAlive reports whether the process pid runs: this one, or another
// the system still has.
func processAlive(pid int) bool {
	if pid == os.Getpid() {
		return true
	}
	if pid <= 0 {
		return false
	}
	// EPERM is a process that runs as another user.
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
