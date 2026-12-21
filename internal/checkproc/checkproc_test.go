package checkproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/store/storetest"
)

// listenEnv makes the test binary a stand-in web server: it holds a port
// and writes its pid and port to the named file, as a check's Playwright
// server holds its port.
const listenEnv = "AFM_CHECKPROC_LISTEN"

func TestMain(m *testing.M) {
	if path := os.Getenv(listenEnv); path != "" {
		serve(path)
		return
	}
	os.Exit(m.Run())
}

func serve(path string) {
	l, err := new(net.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	body := fmt.Sprintf("%d %d", os.Getpid(), l.Addr().(*net.TCPAddr).Port)
	if os.WriteFile(path+".tmp", []byte(body), 0o600) != nil || os.Rename(path+".tmp", path) != nil {
		os.Exit(2)
	}
	for {
		c, err := l.Accept()
		if err == nil {
			_ = c.Close()
		}
	}
}

// server is the background child a check started: its pid and port.
type server struct {
	pid, port int
}

// serverCommand is a check that starts a server in the background, waits
// for it to hold its port and then, by end, exits or waits for it.
func serverCommand(ctx context.Context, t *testing.T, dir, end string) *exec.Cmd {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := `"$BIN" & while [ ! -s server ]; do sleep 0.05; done; ` + end
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "BIN="+bin, listenEnv+"="+filepath.Join(dir, "server"))
	return cmd
}

// started waits for the server the check in dir started.
func started(t *testing.T, dir string) server {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, err := os.ReadFile(filepath.Join(dir, "server")) //nolint:gosec // G304: the test's own file.
		if err == nil {
			f := strings.Fields(string(b))
			pid, _ := strconv.Atoi(f[0])
			port, _ := strconv.Atoi(f[1])
			s := server{pid: pid, port: port}
			t.Cleanup(func() { _ = syscall.Kill(s.pid, syscall.SIGKILL) })
			return s
		}
		if time.Now().After(deadline) {
			t.Fatal("the check's server never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// assertGone fails unless s has ended and its port is free.
func assertGone(t *testing.T, s server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ended := errors.Is(syscall.Kill(s.pid, 0), syscall.ESRCH)
		free := false
		if l, err := new(net.ListenConfig).Listen(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", s.port)); err == nil {
			_ = l.Close()
			free = true
		}
		if ended && free {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the check's server still runs: pid %d ended = %v, port %d free = %v", s.pid, ended, s.port, free)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunStopsWhatTheCheckStartedWhenTheCheckEnds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		end  string // how the check's script ends
		stop bool   // whether afm stops the check while it runs
	}{
		{name: "the check exits", end: "exit 0"},
		{name: "afm stops the check", end: "wait", stop: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd := serverCommand(ctx, t, dir, c.end)
			done := make(chan error, 1)
			go func() { done <- Run(ctx, cmd, nil) }()
			s := started(t, dir)
			if c.stop {
				cancel()
			}
			select {
			case err := <-done:
				// Either end will do, a clean exit or a stop: what counts is
				// that no process outlives it.
				_ = err
			case <-time.After(20 * time.Second):
				t.Fatal("Run did not return")
			}
			assertGone(t, s)
		})
	}
}

// A check whose output afm reads, as every real check's is, ends when its
// script does, even though a child it left running holds that output open:
// the child is stopped and the check's result comes at once, not at its
// timeout.
func TestRunEndsWhenTheScriptEndsThoughAChildHoldsItsOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cmd := serverCommand(context.Background(), t, dir, "echo started; exit 0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), cmd, nil) }()
	s := started(t, dir)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want the script's own success", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return once the script ended")
	}
	if !strings.Contains(out.String(), "started") {
		t.Errorf("output = %q, want what the script printed", out.String())
	}
	assertGone(t, s)
}

// deadPID is the pid of a process that has ended, as an afm that a restart
// replaced.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// leftover starts the check in dir in a group of its own and leaves it
// running, as an afm that ended without stopping it did, and records the
// group as that afm, conductor, did.
func leftover(t *testing.T, st *store.Store, run int64, dir string, conductor int) (int, server) {
	t.Helper()
	cmd := serverCommand(context.Background(), t, dir, "wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	pgid := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	if _, err := st.AddCheckGroup(context.Background(), store.CheckGroup{PGID: pgid, RunID: run, Dir: dir, Conductor: conductor}); err != nil {
		t.Fatal(err)
	}
	return pgid, started(t, dir)
}

func TestStopLeftoversStopsTheChecksAnEarlierAfmLeftRunning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	run := mustRun(t, st)

	_, stray := leftover(t, st, run, t.TempDir(), deadPID(t))
	liveGroup, live := leftover(t, st, run, t.TempDir(), os.Getpid())

	StopLeftovers(ctx, st, nil)

	assertGone(t, stray)
	if errors.Is(syscall.Kill(live.pid, 0), syscall.ESRCH) {
		t.Error("a check of a running afm was stopped")
	}
	got, err := st.ListCheckGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].PGID != liveGroup {
		t.Errorf("recorded groups = %+v, want only the running afm's group %d", got, liveGroup)
	}
}

func TestStopLeftoversForgetsAGroupThatNoLongerRunsThere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	run := mustRun(t, st)
	// A group id the system gave to some other group since: this test's
	// own, which runs elsewhere.
	if _, err := st.AddCheckGroup(ctx, store.CheckGroup{PGID: syscall.Getpgrp(), RunID: run, Dir: t.TempDir(), Conductor: deadPID(t)}); err != nil {
		t.Fatal(err)
	}

	StopLeftovers(ctx, st, nil)

	got, err := st.ListCheckGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("recorded groups = %+v, want none", got)
	}
}

func TestRunRecordsTheCheckGroupWhileItRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	run := mustRun(t, st)
	dir := t.TempDir()
	cmd := serverCommand(ctx, t, dir, "kill $!; wait")
	var during []store.CheckGroup
	if err := Run(ctx, cmd, &Recorder{Groups: recording{st, &during}, RunID: run}); err != nil {
		t.Logf("check: %v", err)
	}
	if len(during) != 1 || during[0].Dir != dir || during[0].PGID != cmd.Process.Pid || during[0].RunID != run {
		t.Errorf("groups recorded as the check started = %+v, want its own group in %s", during, dir)
	}
	got, err := st.ListCheckGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("recorded groups after the check = %+v, want none", got)
	}
}

// recording is a store that also notes each group added.
type recording struct {
	*store.Store
	added *[]store.CheckGroup
}

func (r recording) AddCheckGroup(ctx context.Context, g store.CheckGroup) (store.CheckGroup, error) {
	g, err := r.Store.AddCheckGroup(ctx, g)
	*r.added = append(*r.added, g)
	return g, err //nolint:wrapcheck // the store's own error
}

func mustRun(t *testing.T, st *store.Store) int64 {
	t.Helper()
	r, err := st.CreateRun(context.Background(), store.Run{Epic: "E", StartedBy: "test", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}
