package scheduler

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// DEV-1 holds db, in its
// review gate or still building, when afm stops; DEV-2, wanting db, was
// resumed by an operator's decision and waits on DEV-1. When the run
// continues, DEV-1 keeps db and goes on first, and DEV-2 waits for it.
func TestRestartKeepsLeasesAheadOfAnOperatorResume(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		stop func(r *rig, stop func())
		// rounds has reviewers ask for changes on DEV-1's pull request,
		// whose round the stop cuts short. A review fix round holds no
		// lease until its push, so it has none to keep and DEV-2
		// may go on first.
		rounds bool
	}{
		{"in its review gate", stopInGate(1), false},
		{"in its review rounds", stopInGate(2), true},
		{"building", stopBuilding, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, p := operatorResumed(t)
			stopWithResume(t, r, p, tc.stop, tc.rounds)
			logs := continueRun(t, r, p, !tc.rounds)
			checkKeptDB(t, r, logs, !tc.rounds)
			for _, k := range []string{"DEV-1", "DEV-2"} {
				if got := r.ticket(t, k).State; got != StateDone {
					t.Errorf("%s = %s, want done", k, got)
				}
			}
		})
	}
}

// checkKeptDB checks DEV-1 kept db across the restart, once, when kept is
// set, and kept nothing otherwise.
func checkKeptDB(t *testing.T, r *rig, logs string, kept bool) {
	t.Helper()
	want := `msg="kept db across the restart" ticket=DEV-1`
	if !kept {
		if strings.Contains(logs, want) {
			t.Errorf("log has %s, want nothing kept by a fix round that held no lease:\n%s", want, logs)
		}
		return
	}
	wantKeptEvent(t, r, "DEV-1", "kept db across the restart")
	if strings.Count(logs, want) != 1 {
		t.Errorf("log has not one line %s:\n%s", want, logs)
	}
}

// stopWithResume runs the first start of the run until stopAt stops it,
// once an operator resumed DEV-2 and the scheduler has seen it since.
func stopWithResume(t *testing.T, r *rig, p plan.Plan, stopAt func(r *rig, stop func()), rounds bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopAt(r, func() {
		resumeByOperator(t, r, "DEV-2")
		// Two lists, so one whole pass began after the resume was saved.
		passes(t, r, 2)
		cancel()
	})
	first := r.planned(t, 2, p)
	if rounds {
		r.shipper.autoMerge = false
		first.d.Reviews = &fakeReviewer{}
	}
	if err := finish(t, runAsync(ctx, first)); err == nil {
		t.Fatal("first start: Run ended without the stop")
	}
	if got := r.ticket(t, "DEV-1").State; got != StateInterrupted {
		t.Fatalf("DEV-1 = %s after the stop, want interrupted", got)
	}
	for _, req := range r.builder.starts {
		if keyOf(req.Dir) == "DEV-2" {
			t.Fatal("DEV-2 started while DEV-1 held db, want it waiting")
		}
	}
}

// continueRun continues the run, checks DEV-1 went on first holding db when
// first is set, and returns its log.
func continueRun(t *testing.T, r *rig, p plan.Plan, first bool) string {
	t.Helper()
	// The pull request a review round left open merges once published
	// again, as new ones do as they open.
	r.shipper.mu.Lock()
	r.shipper.autoMerge = true
	r.shipper.onPublish = func(key string) {
		if n, ok := r.shipper.published[key]; ok {
			r.shipper.merged[n] = true
		}
	}
	r.shipper.mu.Unlock()
	seen := watchFirstTurn(t, r, "DEV-1")
	s := r.planned(t, 2, p)
	var logs bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logs, nil))
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("continue: Run: %v", err)
	}
	if first {
		seen.check(t)
	}
	return logs.String()
}

// operatorResumed is a run where DEV-1 and DEV-2 both produce db, the plan
// builds DEV-2 first, and DEV-2 is held for a person.
func operatorResumed(t *testing.T) (*rig, plan.Plan) {
	t.Helper()
	r := newRig(t, "DEV-1", "DEV-2")
	r.sandboxes.kept = true
	r.surface(t, "db", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	p := plan.Derive([]plan.Surface{{Name: "db", Paths: []string{"db/**"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"db"}, Size: plan.SizeL}, {Key: "DEV-2", Produces: []string{"db"}, Size: plan.SizeS}}, nil)
	if err := r.tracker.MoveTo(context.Background(), "DEV-2", "Backlog"); err != nil {
		t.Fatal(err)
	}
	savedBefore(t, r, r.runID, store.Ticket{Key: "DEV-2", State: StateHeld, Branch: "dev-2-title-dev-2", Attempts: 1}, "sess-DEV-2")
	return r, p
}

// stopInGate runs stop as DEV-1's review gate begins for the nth time,
// which the stop then cuts short: the first is its build's, the second its
// first review round's.
func stopInGate(n int) func(r *rig, stop func()) {
	return func(r *rig, stop func()) {
		r.gate.judge = func(in review.Input, run int) review.Outcome {
			if in.Key == "DEV-1" && run == n {
				stop()
				return review.Outcome{}
			}
			return review.Outcome{Passed: true}
		}
	}
}

// stopBuilding runs stop as DEV-1's first builder starts, which the stop
// then cuts short.
func stopBuilding(r *rig, stop func()) {
	r.builder.scripts["DEV-1"] = []turn{{err: context.Canceled}}
	var once sync.Once
	r.builder.onStart = func(key string) {
		if key == "DEV-1" {
			once.Do(stop)
		}
	}
}

// resumeByOperator resumes key as an answered decision does.
func resumeByOperator(t *testing.T, r *rig, key string) {
	t.Helper()
	ctx := context.Background()
	tk, err := r.store.GetTicket(ctx, r.runID, key)
	if err != nil {
		t.Fatal(err)
	}
	rs := store.Resume{RunID: r.runID, TicketKey: key, By: "ana", Reason: reasonHeldForDecision + "21"}
	if _, err := ResumeTicket(ctx, r.tracker, r.store, "Todo", true, tk, rs); err != nil {
		t.Fatal(err)
	}
}

// firstTurn is what held as a ticket's builder first took a turn after the
// restart: its leases, the other ticket's, and whether the other had
// started.
type firstTurn struct {
	mu        sync.Mutex
	taken     bool
	held      []string
	other     []string
	overtaken bool
}

// watchFirstTurn records, as key's builder first starts or resumes, what
// key and DEV-2 hold and whether DEV-2 started before it.
func watchFirstTurn(t *testing.T, r *rig, key string) *firstTurn {
	t.Helper()
	seen := &firstTurn{}
	record := func(k string) {
		seen.mu.Lock()
		defer seen.mu.Unlock()
		if seen.taken {
			return
		}
		if k != key {
			seen.overtaken = true
			return
		}
		seen.taken = true
		seen.held, seen.other = r.granted(t, key), r.granted(t, "DEV-2")
	}
	r.builder.mu.Lock()
	r.builder.onStart, r.builder.onResume = record, record
	r.builder.mu.Unlock()
	return seen
}

// check checks DEV-1 went on first, holding db, while DEV-2 held nothing.
func (seen *firstTurn) check(t *testing.T) {
	t.Helper()
	seen.mu.Lock()
	defer seen.mu.Unlock()
	if !seen.taken || seen.overtaken {
		t.Fatalf("DEV-1 went on first = %v, overtaken by DEV-2 = %v; want DEV-1 first", seen.taken, seen.overtaken)
	}
	if !slices.Equal(seen.held, []string{"db"}) {
		t.Errorf("DEV-1 held %v as it went on, want db kept", seen.held)
	}
	if len(seen.other) != 0 {
		t.Errorf("DEV-2 held %v as DEV-1 went on, want it waiting", seen.other)
	}
}
