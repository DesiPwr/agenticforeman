package checkrun

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// draining is a disk each reading has 4 GB less of, from start.
type draining struct {
	mu   sync.Mutex
	free int64
}

func (d *draining) read(context.Context) (disk.Space, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.free -= 4 * disk.GB
	return disk.Space{HostFree: d.free}, nil
}

func TestAHostCheckFillingTheDiskIsStopped(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "timing", Command: "echo writing; sleep 30"}))
	g := &disk.Guard{Read: (&draining{free: 30 * disk.GB}).read, Every: 5 * time.Millisecond}
	r.start(t, Config{Disk: g})
	res := r.finished(t, r.record(t, EventRequested, ask("timing")))
	if res.Passed || !strings.Contains(res.Output, "stopped: the check was filling the disk") {
		t.Errorf("result = %+v, want it stopped for filling the disk", res)
	}
	if res.Took > 10*time.Second {
		t.Errorf("the check ran %v, want it stopped at the floor", res.Took)
	}
}

// blockingDocker runs an in-stack check until it is stopped.
type blockingDocker struct {
	mu    sync.Mutex
	calls []string
}

func (f *blockingDocker) Run(ctx context.Context, _ string, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(args, " "))
	f.mu.Unlock()
	if slices.Contains(args, "run") {
		<-ctx.Done()
		return "", fmt.Errorf("check stopped: %w", ctx.Err())
	}
	return "", nil
}

func (f *blockingDocker) called(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, sub) })
}

func TestAnInStackCheckFillingTheDiskIsStoppedAndItsStackRemoved(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "timing", Command: "go test ./timing", InStack: true}))
	r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
		ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
	d := &blockingDocker{}
	g := &disk.Guard{Read: (&draining{free: 30 * disk.GB}).read, Every: 5 * time.Millisecond}
	r.start(t, Config{Docker: d, Disk: g})
	res := r.finished(t, r.record(t, EventRequested, ask("timing")))
	if res.Passed || !strings.Contains(res.Output, "stopped: the check was filling the disk") {
		t.Errorf("result = %+v, want it stopped for filling the disk", res)
	}
	if !d.called("-p afm1-dev-1 -f /wt/.compose/afm1-dev-1.json --project-directory /wt/dev-1 down --volumes --remove-orphans") {
		t.Errorf("stack not removed with its volumes: %v", d.calls)
	}
	evs, err := r.st.ListSubjectEvents(context.Background(), r.runID, key, sandbox.EventStack)
	if err != nil {
		t.Fatal(err)
	}
	var st sandbox.StackStatus
	_ = json.Unmarshal([]byte(evs[len(evs)-1].Body), &st)
	if st.Health != sandbox.HealthRemoved || !strings.HasPrefix(st.Reason, "stopped: the check was filling the disk") {
		t.Errorf("last stack event = %+v, want it removed, saying why", st)
	}
}

func TestACheckWaitsWhileTheDiskIsLow(t *testing.T) {
	r := newRig(t)
	r.record(t, EventChecks, hostSet(t, Check{Name: "unit", Command: "echo fine"}))
	var mu sync.Mutex
	free := 8 * disk.GB
	var notes []string
	g := &disk.Guard{Every: 5 * time.Millisecond,
		Read: func(context.Context) (disk.Space, error) {
			mu.Lock()
			defer mu.Unlock()
			return disk.Space{HostFree: free}, nil
		},
		Note: func(_ context.Context, key, reason string) {
			mu.Lock()
			defer mu.Unlock()
			notes = append(notes, key+": "+reason)
		}}
	r.start(t, Config{Disk: g})
	id := r.record(t, EventRequested, ask("unit"))
	// The guard notes the wait once it holds the check: room is made only
	// then, however late the runner picks the request up.
	awaitState(t, "the check to wait for room", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(notes) > 0
	})
	if _, started, _ := StartedOf(context.Background(), r.st, r.runID, key, id); started {
		t.Fatal("the check started while the disk was low")
	}
	mu.Lock()
	free = 90 * disk.GB
	mu.Unlock()
	if res := r.finished(t, id); !res.Passed {
		t.Errorf("result = %+v, want it run once there was room", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 2 || notes[0] != "DEV-1: low disk: 8.0 GB free on the host, under 20 GB" || notes[1] != "DEV-1: " {
		t.Errorf("notes = %q, want the wait and its end", notes)
	}
}
