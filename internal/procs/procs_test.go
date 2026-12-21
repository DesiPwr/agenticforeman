package procs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// stray starts a process that leads its own group in dir, as the Claude
// CLI runner starts an agent, and reaps it when it ends. The returned
// channel closes once it has ended.
func stray(t *testing.T, dir string) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "sleep", "60")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-ended
	})
	return cmd.Process.Pid, ended
}

func TestInDirFindsALiveProcessInItsDirectoryOnly(t *testing.T) {
	t.Parallel()
	dir, other := t.TempDir(), t.TempDir()
	pid, _ := stray(t, dir)
	cases := []struct {
		name string
		pid  int
		dir  string
		want bool
	}{
		{"in its directory", pid, dir, true},
		{"in another directory", pid, other, false},
		{"no process", 0, dir, false},
		{"a process that is not running", 1 << 22, dir, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := InDir(context.Background(), c.pid, c.dir)
			if err != nil {
				t.Fatalf("InDir: %v", err)
			}
			if got != c.want {
				t.Errorf("InDir(%d, %s) = %v, want %v", c.pid, c.dir, got, c.want)
			}
		})
	}
}

func TestStopEndsTheProcessGroup(t *testing.T) {
	t.Parallel()
	pid, ended := stray(t, t.TempDir())
	if err := Stop(context.Background(), pid, time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the process still runs after Stop")
	}
}

func TestStopKillsAProcessThatIgnoresTheSignalToEnd(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(context.Background(), "sh", "-c", `trap "" TERM; while :; do sleep 0.05; done`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	if err := Stop(context.Background(), cmd.Process.Pid, 200*time.Millisecond); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the process still runs after Stop")
	}
}

// A group already asked to end, as a stopped check's is, may hold only a
// child its leader left, ended and not yet reaped; Stop still sees it end.
func TestStopEndsAGroupAlreadyAskedToEnd(t *testing.T) {
	t.Parallel()
	for range 50 {
		dir := t.TempDir()
		cmd := exec.CommandContext(context.Background(), "sh", "-c", "sleep 300 & echo $! > child; wait")
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pgid := cmd.Process.Pid
		t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		for {
			if _, err := os.Stat(filepath.Join(dir, "child")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		_ = cmd.Wait()
		if err := Stop(context.Background(), pgid, 5*time.Second); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}
}

func TestGroupInDirFindsAGroupWithAMemberInOrBelowItsDirectory(t *testing.T) {
	t.Parallel()
	dir, other := t.TempDir(), t.TempDir()
	sub := filepath.Join(dir, "web")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	inDir, _ := stray(t, dir)
	below, _ := stray(t, sub)
	cases := []struct {
		name string
		pgid int
		dir  string
		want bool
	}{
		{"a member in the directory", inDir, dir, true},
		{"a member below the directory", below, dir, true},
		{"no member in the directory", inDir, other, false},
		{"no group", 0, dir, false},
		{"a group that is not running", 1 << 22, dir, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := GroupInDir(context.Background(), c.pgid, c.dir)
			if err != nil {
				t.Fatalf("GroupInDir: %v", err)
			}
			if got != c.want {
				t.Errorf("GroupInDir(%d, %s) = %v, want %v", c.pgid, c.dir, got, c.want)
			}
		})
	}
}
