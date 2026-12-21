package app

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
)

// leftoverDocker lists one check container whose afm has ended, and records
// what it is asked.
type leftoverDocker struct {
	mu    sync.Mutex
	pid   int
	calls []string
}

func (d *leftoverDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, strings.Join(args, " "))
	if args[0] == "ps" {
		return fmt.Sprintf("afm24-xy-4055-afm-check-1\t%d\n", d.pid), nil
	}
	return "", nil
}

func (d *leftoverDocker) commands() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

// endedPID is the ID of a process that has run and ended.
func endedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// A check container an earlier afm left running is removed before the run
// admits any ticket.
func TestARunRemovesLeftoverCheckContainersBeforeItBuilds(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	d := &leftoverDocker{pid: endedPID(t)}
	var before []string
	err := withChecks(context.Background(), f.st, f.run.ID, runChecks{docker: d}, nil, func(context.Context) error {
		before = d.commands()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(before, "rm -f afm24-xy-4055-afm-check-1") {
		t.Errorf("docker calls before the build %q; want the leftover check container removed", before)
	}
}

// A check the gate ran is recorded finished even when the run stopped while
// it ran, as stopping the server does.
func TestAStackEventIsRecordedAfterTheRunStops(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body := `{"name":"in-stack: make e2e","output":"cancelled before it finished"}`
	recordStack(f.st, f.run.ID, nil)(ctx, "DEV-1", checkrun.EventFinished, body)
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, "DEV-1", checkrun.EventFinished)
	if err != nil || len(evs) != 1 || evs[0].Body != body {
		t.Errorf("events = %v, %v; want the finished check", evs, err)
	}
}
