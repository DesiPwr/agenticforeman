package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
)

// exitError is what the docker CLI gives for a command that ran and failed.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitError) ExitCode() int { return int(e) }

// recorder keeps what a manager records about its stacks.
type recorder struct {
	mu     sync.Mutex
	events []recorded
}

type recorded struct{ key, kind, body string }

func (r *recorder) record(_ context.Context, key, kind, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, recorded{key, kind, body})
}

func (r *recorder) last(t *testing.T, kind string, v any) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].kind == kind {
			if err := json.Unmarshal([]byte(r.events[i].body), v); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no %s event in %v", kind, r.events)
}

func runnerManager(t *testing.T, d *fakeDocker, rec *recorder) (*Manager, Sandbox) {
	t.Helper()
	f := newFixture(t)
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm17", Docker: d,
		Stack: &Stack{Runner: &Runner{Image: "golang:1.25"}, TestCommand: "go test -run {test} {package}"}, Record: rec.record})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.now = func() time.Time { return time.Unix(1795000000, 0) }
	t.Cleanup(m.Close)
	sb, err := m.Create(context.Background(), "DEV-1", "first")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return m, sb
}

func TestCreateWithARunnerSharesOneNamespace(t *testing.T) {
	d := &fakeDocker{config: sampleConfig}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)

	calls := d.commands()
	made := slices.Index(calls, "docker volume create "+cacheVolume)
	up := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, " up ") })
	if made < 0 || up < 0 || made > up {
		t.Errorf("docker calls %q; want the shared cache made before up", calls)
	}
	gen, err := os.ReadFile(m.composeFile(sb.Project))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(gen, &cfg); err != nil {
		t.Fatal(err)
	}
	if service(t, cfg, "db")["network_mode"] != "service:"+nsService {
		t.Errorf("db is not in the namespace: %v", service(t, cfg, "db"))
	}
	if service(t, cfg, checkService)["working_dir"] != sb.Dir {
		t.Errorf("runner does not work in the ticket's worktree %s", sb.Dir)
	}

	var st StackStatus
	rec.last(t, EventStack, &st)
	want := StackStatus{Project: sb.Project, Health: HealthHealthy, Dir: sb.Dir, ComposeFile: m.composeFile(sb.Project),
		InStack: true, TestCommand: "go test -run {test} {package}", RunnerImage: "golang:1.25"}
	if st != want {
		t.Errorf("stack event = %+v, want %+v", st, want)
	}
}

func TestStackCheckRunsInTheRunnerAndRecordsTheResult(t *testing.T) {
	tests := []struct {
		name     string
		out      string
		err      error
		passed   bool
		exitCode int
	}{
		{name: "passes", out: "ok  ./convoy 1.2s", passed: true},
		{name: "fails", out: "--- FAIL: TestLogin", err: exitError(1), exitCode: 1},
		{name: "docker fails", err: errors.New("no such service"), exitCode: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkStackCheck(t, tt.out, tt.err, tt.passed, tt.exitCode) })
	}
}

func checkStackCheck(t *testing.T, out string, runErr error, passed bool, exitCode int) {
	t.Helper()
	d := &fakeDocker{config: sampleConfig, checkOut: out, checkErr: runErr}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)

	got, err := m.StackCheck(context.Background(), sb.Key, "integration", "go test ./convoy/...", "gate", time.Minute)
	if err != nil {
		t.Fatalf("StackCheck: %v", err)
	}
	if got.Passed != passed || got.Exit != exitCode || !strings.Contains(got.Output, out) {
		t.Errorf("result = %+v, want passed %v, exit %d, output %q", got, passed, exitCode, out)
	}
	if runErr != nil && !strings.Contains(got.Output, runErr.Error()) {
		t.Errorf("output %q does not say why it failed", got.Output)
	}
	calls := d.commands()
	wantCall := "afm17-dev-1 --profile afm-check run --rm --no-deps -T --name afm17-dev-1-afm-check-1795000000000000000 " +
		fmt.Sprintf("--label %s=%d ", ownerLabel, os.Getpid()) + "afm-check sh -c exec 2>&1; go test ./convoy/..."
	if calls[len(calls)-1] != wantCall {
		t.Errorf("last docker call:\n%s\nwant\n%s", calls[len(calls)-1], wantCall)
	}
	var rc CheckRun
	rec.last(t, EventStackCheck, &rc)
	if rc.Name != "integration" || rc.By != "gate" || rc.Passed != passed || rc.Command != "go test ./convoy/..." {
		t.Errorf("recorded %+v", rc)
	}
}

func TestStackCheckThatTimesOutRemovesItsContainer(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkBlock: true}
	m, sb := runnerManager(t, d, &recorder{})
	got, err := m.StackCheck(context.Background(), sb.Key, "slow", "sleep 999", "gate", 50*time.Millisecond)
	if err != nil {
		t.Fatalf("StackCheck: %v", err)
	}
	if got.Passed || !strings.Contains(got.Output, "timed out") {
		t.Errorf("result = %+v, want a failure that says it timed out", got)
	}
	calls := d.commands()
	if calls[len(calls)-1] != "docker rm -f afm17-dev-1-afm-check-1795000000000000000" {
		t.Errorf("last docker call = %q, want the check's container removed", calls[len(calls)-1])
	}
}

// fillingDisk is a disk that a running check fills: each reading has less
// free in Docker, until the stack is removed and the space comes back.
type fillingDisk struct {
	mu      sync.Mutex
	d       *fakeDocker
	free    int64
	reads   int
	removed bool
}

func (f *fillingDisk) read(context.Context) (disk.Space, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if !f.removed && count(f.d.commands(), "afm17-dev-1 down --volumes") > 0 {
		f.removed, f.free = true, f.free+40*disk.GB
	}
	if !f.removed {
		f.free -= 4 * disk.GB
	}
	return disk.Space{HostFree: 500 * disk.GB, DockerFree: f.free, Docker: true}, nil
}

func TestACheckFillingTheDiskIsStoppedAndItsStackRemoved(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkBlock: true}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)
	fill := &fillingDisk{d: d, free: 24 * disk.GB}
	m.cfg.Disk = &disk.Guard{Read: fill.read, Every: time.Millisecond}

	got, err := m.StackCheck(context.Background(), sb.Key, "timing", "write 60M rows", "gate", time.Minute)
	if err != nil {
		t.Fatalf("StackCheck: %v", err)
	}
	want := "stopped: the check was filling the disk (40 GB used by its stack)"
	if got.Passed || !strings.Contains(got.Output, want) {
		t.Errorf("result = %+v, want a failure that says %q", got, want)
	}
	if count(d.commands(), "afm17-dev-1 down --volumes --remove-orphans") != 1 {
		t.Errorf("stack not removed with its volumes:\n%s", strings.Join(d.commands(), "\n"))
	}
	var st StackStatus
	rec.last(t, EventStack, &st)
	if st.Health != HealthRemoved || st.Reason != want {
		t.Errorf("stack event = %+v, want removed because %q", st, want)
	}
}

func TestACheckWaitsForDiskSpaceBeforeItStarts(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkOut: "ok"}
	m, sb := runnerManager(t, d, &recorder{})
	var mu sync.Mutex
	free := 12 * disk.GB
	var notes []string
	m.cfg.Disk = &disk.Guard{Every: time.Millisecond,
		Read: func(context.Context) (disk.Space, error) {
			mu.Lock()
			defer mu.Unlock()
			if len(notes) > 0 && count(d.commands(), "afm17-dev-1 --profile afm-check") > 0 {
				t.Error("the check started while the disk was low")
			}
			return disk.Space{HostFree: free}, nil
		},
		Note: func(_ context.Context, key, reason string) {
			mu.Lock()
			defer mu.Unlock()
			notes = append(notes, key+": "+reason)
			free = 80 * disk.GB // someone clears space
		}}
	got, err := m.StackCheck(context.Background(), sb.Key, "unit", "go test ./...", "gate", time.Minute)
	if err != nil || !got.Passed {
		t.Fatalf("StackCheck = %+v, %v", got, err)
	}
	if len(notes) == 0 || notes[0] != "DEV-1: low disk: 12 GB free on the host, under 20 GB" {
		t.Errorf("notes = %q, want the ticket noted as waiting for disk", notes)
	}
}

// admitter holds a check for wait, recording what it asked for and what
// ended it.
type admitter struct {
	mu    sync.Mutex
	wait  time.Duration
	asked []string
	ended []CheckRun
	d     *fakeDocker
	early bool // the check ran before it was admitted
}

func (a *admitter) AdmitCheck(_ context.Context, key, name string) (func(context.Context, CheckRun), error) {
	time.Sleep(a.wait)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, key+" "+name)
	a.early = count(a.d.commands(), "afm17-dev-1 --profile afm-check") > 0
	return func(_ context.Context, rc CheckRun) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.ended = append(a.ended, rc)
	}, nil
}

// An in-stack check waits for the check queue to admit it before it
// starts, and the wait does not count against its timeout; once it ends
// the queue is told what it ran.
func TestACheckWaitsForTheQueueAndTheWaitIsNotItsTimeout(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkOut: "ok"}
	m, sb := runnerManager(t, d, &recorder{})
	a := &admitter{wait: 80 * time.Millisecond, d: d}
	m.SetAdmit(a)
	got, err := m.StackCheck(context.Background(), sb.Key, "in-stack: make test", "make test", "gate", 40*time.Millisecond)
	if err != nil || !got.Passed {
		t.Fatalf("StackCheck = %+v, %v; want it to pass, the queue's wait not counted against its timeout", got, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.asked) != 1 || a.asked[0] != "DEV-1 in-stack: make test" || a.early {
		t.Errorf("asked = %q, ran early = %v; want the check admitted once before it ran", a.asked, a.early)
	}
	if len(a.ended) != 1 || !a.ended[0].Passed {
		t.Errorf("ended = %+v; want the queue told the check's run", a.ended)
	}
}

func TestStackCheckRefusesWithoutARunner(t *testing.T) {
	f := newFixture(t)
	m := f.stackManager(t, &fakeDocker{config: sampleConfig}, Stack{})
	if _, err := m.StackCheck(context.Background(), "DEV-1", "x", "true", "gate", time.Minute); err == nil {
		t.Error("StackCheck on a stack with no runner succeeded")
	}
}

func TestStackHealthFollowsTheStack(t *testing.T) {
	d := &fakeDocker{config: sampleConfig}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)
	var st StackStatus
	if _, err := m.Fail(context.Background(), sb); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	rec.last(t, EventStack, &st)
	if st.Health != HealthRemoved {
		t.Errorf("health after Fail = %q, want %q", st.Health, HealthRemoved)
	}
	if err := m.Ready(context.Background(), sb); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	rec.last(t, EventStack, &st)
	if st.Health != HealthRemoved {
		t.Errorf("health after Ready = %q, want %q", st.Health, HealthRemoved)
	}
}

func TestAFailedStackIsRecordedWithWhy(t *testing.T) {
	f := newFixture(t)
	rec := &recorder{}
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "origin", Run: "afm17",
		Docker: &fakeDocker{config: sampleConfig, upFails: 2}, Stack: &Stack{}, Record: rec.record})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background(), "DEV-2", "x"); err == nil {
		t.Fatal("Create succeeded, want the health check to fail")
	}
	var st StackStatus
	rec.last(t, EventStack, &st)
	if st.Health != HealthFailed || !strings.Contains(st.Reason, "unhealthy") {
		t.Errorf("stack event = %+v, want failed with the reason", st)
	}
}
