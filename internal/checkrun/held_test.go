package checkrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
)

// holds is an operator's afm hold of the test's ticket, which a test sets
// and lifts as the run would take it and afm resume would end it.
type holds struct {
	mu sync.Mutex
	by string
}

func (h *holds) set(by string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.by = by
}

func (h *holds) held(_ context.Context, k string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.by, k == key && h.by != ""
}

// cancelled is the cancel recorded for request id, and whether there is one.
func (r rig) cancelled(t *testing.T, id int64) (Cancelled, bool) {
	t.Helper()
	evs, err := r.st.ListSubjectEvents(context.Background(), r.runID, key, EventCancelled)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		var c Cancelled
		if json.Unmarshal([]byte(e.Body), &c) == nil && c.Request == id {
			return c, true
		}
	}
	return Cancelled{}, false
}

// assertStoppedByHold checks request id ended failed, saying the operator's
// hold stopped it, with its cancel recorded.
func (r rig) assertStoppedByHold(t *testing.T, id int64, res Result) {
	t.Helper()
	if res.Passed || !strings.Contains(res.Output, "naresh held DEV-1 with afm hold") {
		t.Errorf("result = %+v, want it failed, saying the operator's hold stopped it", res)
	}
	if c, ok := r.cancelled(t, id); !ok || c.Ticket != key || c.HeldBy != "naresh" {
		t.Errorf("cancel = %+v (recorded %v), want one for %s held by naresh", c, ok, key)
	}
}

// pidIn waits for the pid a check wrote to file in dir.
func pidIn(t *testing.T, dir, file string) int {
	t.Helper()
	var pid int
	awaitState(t, "the check to start", func() bool {
		b, err := os.ReadFile(filepath.Join(dir, file)) //nolint:gosec // G304: the test's own file.
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	})
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

// An operator's hold stops a host check that would run long: its process
// group is killed soon after, its result says the hold stopped it, and
// nothing is left running. Once resumed, a new check of the ticket runs.
func TestAHoldStopsTheTicketsRunningHostCheck(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "e2e", Command: "sleep 300 & echo $! > child; wait"}, Check{Name: "unit", Command: "echo ran"})
	r.record(t, EventChecks, set)
	h := &holds{}
	r.start(t, Config{Groups: r.st, Held: h.held})
	id := r.record(t, EventRequested, ask("e2e"))
	child := pidIn(t, set.Dir, "child")

	h.set("naresh")
	at := time.Now()
	res := r.finished(t, id)
	if took := time.Since(at); took > 30*time.Second {
		t.Errorf("the check stopped %v after the hold, want within 30s", took)
	}
	r.assertStoppedByHold(t, id, res)
	awaitState(t, "the check's child to end", func() bool { return errors.Is(syscall.Kill(child, 0), syscall.ESRCH) })
	if groups, err := r.st.ListCheckGroups(context.Background()); err != nil || len(groups) != 0 {
		t.Errorf("recorded check groups = %+v (%v), want none once the check stopped", groups, err)
	}

	h.set("")
	if again := r.finished(t, r.record(t, EventRequested, ask("unit"))); !again.Passed || again.Output != "ran" {
		t.Errorf("check after the resume = %+v, want it run as ever", again)
	}
}

// A repeated check of a held ticket starts no round after the hold.
func TestAHoldStartsNoFurtherRoundOfARepeatedCheck(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "unit", Command: "echo x >> rounds; echo $$ > pid; sleep 3"})
	r.record(t, EventChecks, set)
	h := &holds{}
	r.start(t, Config{Held: h.held})
	q := ask("unit")
	q.Repeat = 5
	id := r.record(t, EventRequested, q)
	pidIn(t, set.Dir, "pid")

	h.set("naresh")
	res := r.finished(t, id)
	r.assertStoppedByHold(t, id, res)
	b, err := os.ReadFile(filepath.Join(set.Dir, "rounds")) //nolint:gosec // G304: the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Errorf("rounds started = %d, want only the one running as the hold came", n)
	}
}

// A request filed while its ticket is held is refused, saying so, and runs
// nothing.
func TestARequestForAHeldTicketIsRefused(t *testing.T) {
	r := newRig(t)
	set := hostSet(t, Check{Name: "unit", Command: "echo x > ran"})
	r.record(t, EventChecks, set)
	h := &holds{}
	h.set("naresh")
	r.start(t, Config{Held: h.held})
	id := r.record(t, EventRequested, ask("unit"))

	res := r.finished(t, id)
	r.assertStoppedByHold(t, id, res)
	if _, ok, _ := StartedOf(context.Background(), r.st, r.runID, key, id); ok {
		t.Error("the check of a held ticket started")
	}
	if _, err := os.Stat(filepath.Join(set.Dir, "ran")); err == nil {
		t.Error("the check of a held ticket ran its command")
	}
}

// blockedQueue admits no check until its wait ends.
type blockedQueue struct{}

func (blockedQueue) AdmitCheck(ctx context.Context, _, _ string) (func(context.Context, sandbox.CheckRun), error) {
	<-ctx.Done()
	return nil, fmt.Errorf("no room: %w", context.Cause(ctx))
}

// A request waiting in the check queue as its ticket is held never starts,
// and one running in the stack has its container stopped.
func TestAHoldStopsTheTicketsInStackChecks(t *testing.T) {
	tests := []struct {
		name  string
		admit sandbox.Admitter
		ran   bool
	}{
		{name: "waiting in the check queue", admit: blockedQueue{}},
		{name: "running in the stack", ran: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.record(t, EventChecks, hostSet(t, Check{Name: "convoy", Command: "go test ./convoy", InStack: true}))
			r.record(t, sandbox.EventStack, sandbox.StackStatus{Project: "afm1-dev-1", Health: sandbox.HealthHealthy, Dir: "/wt/dev-1",
				ComposeFile: "/wt/.compose/afm1-dev-1.json", InStack: true, Timeout: time.Minute})
			d := &blockingDocker{}
			h := &holds{}
			r.start(t, Config{Docker: d, Admit: tt.admit, Held: h.held})
			id := r.record(t, EventRequested, ask("convoy"))
			awaitState(t, "the check to start", func() bool {
				if tt.ran {
					return d.called("run --rm")
				}
				waits, err := Queuing(context.Background(), r.st, r.runID, key, id)
				return err == nil && waits
			})

			h.set("naresh")
			r.assertStoppedByHold(t, id, r.finished(t, id))
			if tt.ran && !d.called("rm -f afm1-dev-1-") {
				t.Errorf("the check's container was not stopped: %v", d.calls)
			}
			if !tt.ran && d.called("run --rm") {
				t.Errorf("a check queued as its ticket was held ran: %v", d.calls)
			}
		})
	}
}
