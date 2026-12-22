// Package procs finds and stops agent processes an earlier afm left
// running, so a restart never puts a second builder in a worktree one
// still runs in.
package procs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// pollEvery is how often Stop checks whether the group has ended.
const pollEvery = 20 * time.Millisecond

// InDir reports whether process pid is running with dir as its working
// directory. A process that has ended, or is another user's, is not; a
// recorded pid the system has since given to some other process is not
// either, unless that process happens to run in dir.
func InDir(ctx context.Context, pid int, dir string) (bool, error) {
	if pid <= 0 || !alive(pid) {
		return false, nil
	}
	cwd, err := workDir(ctx, pid)
	if err != nil {
		// Ended between the two checks.
		if !alive(pid) {
			return false, nil
		}
		return false, fmt.Errorf("read the working directory of process %d: %w", pid, err)
	}
	return samePath(cwd, dir), nil
}

// GroupInDir reports whether process group pgid runs and one of its
// processes has dir, or a directory below it, as its working directory. A
// check's group whose leader has ended still counts while a process it
// started runs, as a web server it left behind does; a group id
// the system has since given to an unrelated group does not, unless that
// group happens to run there.
func GroupInDir(ctx context.Context, pgid int, dir string) (bool, error) {
	if pgid <= 0 || errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
		return false, nil
	}
	members, err := groupMembers(ctx, pgid)
	if err != nil {
		return false, err
	}
	for _, pid := range members {
		cwd, err := workDir(ctx, pid)
		if err != nil {
			// Ended since the list, or not ours to read.
			continue
		}
		if within(cwd, dir) {
			return true, nil
		}
	}
	return false, nil
}

// groupMembers lists the processes of group pgid, from ps, which both
// Linux and macOS have with these options.
func groupMembers(ctx context.Context, pgid int) ([]int, error) {
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,pgid=").Output()
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	var pids []int
	for line := range bytes.Lines(out) {
		f := bytes.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(string(f[0]))
		group, err2 := strconv.Atoi(string(f[1]))
		if err1 == nil && err2 == nil && group == pgid {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// within reports whether path is dir or below it, once symlinks are
// resolved.
func within(path, dir string) bool {
	p, d := resolved(path), resolved(dir)
	return p == d || strings.HasPrefix(p, d+string(filepath.Separator))
}

// Stop ends process group pgid: asked to end, then killed if it has not
// within grace. It returns once the group has ended, or an error if it
// would not.
func Stop(ctx context.Context, pgid int, grace time.Duration) error {
	// A group already asked to end may hold only an ended child not yet
	// reaped, which macOS refuses a signal to (EPERM): whether it ends
	// decides, not the signal.
	serr := signalGroup(pgid, syscall.SIGTERM)
	if groupEnded(ctx, pgid, grace) {
		return nil
	}
	if serr != nil {
		return serr
	}
	if err := signalGroup(pgid, syscall.SIGKILL); err != nil {
		return err
	}
	if groupEnded(ctx, pgid, grace) {
		return nil
	}
	return fmt.Errorf("process group %d still runs after it was killed", pgid)
}

func signalGroup(pgid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("signal process group %d: %w", pgid, err)
	}
	return nil
}

// groupEnded waits up to within for every process of the group to end.
func groupEnded(ctx context.Context, pgid int, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(pollEvery)
	}
}

func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// workDir is a process's working directory: from /proc where there is one,
// and from lsof elsewhere, as on macOS.
func workDir(ctx context.Context, pid int) (string, error) {
	if goruntime.GOOS == "linux" {
		cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
		if err != nil {
			return "", fmt.Errorf("read /proc: %w", err)
		}
		return cwd, nil
	}
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output() //nolint:gosec // G204: a pid afm recorded, as a number
	if err != nil {
		return "", fmt.Errorf("lsof: %w", err)
	}
	for line := range bytes.Lines(out) {
		if name, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("n")); ok {
			return string(name), nil
		}
	}
	return "", errors.New("lsof named no working directory")
}

// samePath compares two paths once symlinks are resolved, since macOS puts
// temporary directories under a symlink.
func samePath(a, b string) bool {
	return resolved(a) == resolved(b)
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
