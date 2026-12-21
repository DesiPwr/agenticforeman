package app

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func checkQueueStore(t *testing.T) (*store.Store, store.Run) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "n", State: store.RunRunning, Repo: "acme/pipes"})
	if err != nil {
		t.Fatal(err)
	}
	return st, r
}

// Servers whose stores sit anywhere under the afm home share one lock
// file there; a store elsewhere keeps its own beside it.
func TestCheckLedgerPathIsSharedUnderTheAFMHome(t *testing.T) {
	t.Parallel()
	want := filepath.Join("/Users/n", ".afm", "capacity", "checks.json")
	for _, s := range []string{"/Users/n/.afm/afm.db", "/Users/n/.afm/globex/afm.db"} {
		if got := checkLedgerPath("/Users/n", s); got != want {
			t.Errorf("checkLedgerPath(%s) = %s; want %s", s, got, want)
		}
	}
	if got := checkLedgerPath("/Users/n", "/tmp/t1/afm.db"); got != "/tmp/t1/capacity/checks.json" {
		t.Errorf("a store outside the afm home = %s; want its ledger beside it", got)
	}
}

// Every one test an agent runs in the stack is measured as one check, so
// a new test's name does not run it alone; other checks keep their names.
func TestQueuedNameTakesEveryOneTestAsOne(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"test TestLogin": oneTest, "test ./x/...": oneTest,
		"in-stack: make test": "in-stack: make test", "make test": "make test"} {
		if got := queuedName(in); got != want {
			t.Errorf("queuedName(%q) = %q; want %q", in, got, want)
		}
	}
}

// A waiting check's rank is read from the run: a ticket with an open pull
// request first, then its place in the approved plan's build order.
func TestCheckRankPutsAnOpenPullRequestFirstThenBuildOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := checkQueueStore(t)
	p := plan.Plan{Tickets: []plan.Entry{{Ticket: plan.Ticket{Key: "DEV-3"}}, {Ticket: plan.Ticket{Key: "DEV-2"}}, {Ticket: plan.Ticket{Key: "DEV-9"}}}}
	if err := st.SavePlan(ctx, r.ID, mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
	for _, tk := range []store.Ticket{{RunID: r.ID, Key: "DEV-9", State: "review", PR: 12}, {RunID: r.ID, Key: "DEV-2", State: "building"}} {
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	rank := checkRank(st)
	at := func(key string) capacity.Rank { return rank(ctx, capacity.CheckAsk{Run: r.ID, Key: key}) }
	if got := at("DEV-9"); !got.OpenPR || got.Order != 2 {
		t.Errorf("DEV-9 = %+v; want an open pull request, third in the plan", got)
	}
	if got := at("DEV-3"); got.OpenPR || got.Order != 0 {
		t.Errorf("DEV-3 = %+v; want first in the plan, no pull request", got)
	}
	if got := at("DEV-77"); got.OpenPR || got.Order <= 2 {
		t.Errorf("DEV-77, not in the plan = %+v; want it after every planned ticket", got)
	}
}

// waitForRoomNote waits until key's capacity state is waiting, saying want.
func waitForRoomNote(t *testing.T, st *store.Store, runID int64, key, want string) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	for {
		evs, err := st.ListSubjectEvents(ctx, runID, key, scheduler.CapacityEventKinds...)
		if err != nil {
			t.Fatal(err)
		}
		state, why := scheduler.CapacityState(evs)
		if state == scheduler.CapacityWaiting && strings.Contains(why, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's capacity = %q %q; want it waiting: %s", key, state, why, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The run's check queue notes a waiting check on its ticket as a capacity
// wait naming the room it waits for, records what a check measured beside
// the stack peaks, and admits the next run of it by that measurement.
func TestRunCheckQueueNotesWaitsAndRecordsWhatChecksUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := checkQueueStore(t)
	for _, k := range []string{"DEV-1", "DEV-2"} {
		if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: k, State: "building", Repo: "acme/pipes"}); err != nil {
			t.Fatal(err)
		}
	}
	q := newCheckQueue(st, "mac", filepath.Join(t.TempDir(), "checks.json"), "test",
		func(context.Context) (capacity.MachineRoom, error) {
			return capacity.MachineRoom{Cores: 8, DockerFree: 16 << 30}, nil
		}, nil)
	a := checkAdmitter{q: q, machine: "mac", run: r.ID, repo: repoOfTicket(st, r)}
	first, err := a.AdmitCheck(ctx, "DEV-1", "in-stack: make test")
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan func(context.Context, sandbox.CheckRun), 1)
	go func() {
		done, err := a.AdmitCheck(ctx, "DEV-2", "in-stack: make test")
		if err != nil {
			t.Error(err)
		}
		waited <- done
	}()
	waitForRoomNote(t, st, r.ID, "DEV-2", "waits for room on mac to run in-stack: make test")
	first(ctx, sandbox.CheckRun{Passed: true, Cores: 2.5, CoresPeak: 4, MemoryPeak: 3 << 30})
	(<-waited)(ctx, sandbox.CheckRun{Passed: true})
	got, err := st.CheckUsage(ctx, "acme/pipes", "in-stack: make test")
	if err != nil || got.CoresAvg != 2.5 || got.CoresPeak != 4 || got.MemoryPeak != 3<<30 {
		t.Errorf("recorded = %+v, %v; want what the first run measured", got, err)
	}
	if use, ok := checkUsage(st)(ctx, "acme/pipes", "in-stack: make test"); !ok || use.CoresAvg != 2.5 {
		t.Errorf("usage read back = %+v, %v; want the measurement for the queue", use, ok)
	}
}

// The run's queue and an agent's hub keep their own queues for the same
// run, yet a hub's one test waits behind the run's waiting check with an
// open pull request, even both in one process.
func TestTheRunsQueueAndAHubsKeepOneOrder(t *testing.T) {
	t.Parallel()
	cores := runtime.NumCPU()
	if cores < 2 {
		t.Skip("needs two cores for a check to fit beside another")
	}
	ctx := context.Background()
	st, r := checkQueueStore(t)
	for _, tk := range []store.Ticket{{Key: "DEV-0"}, {Key: "DEV-1", PR: 5}, {Key: "DEV-2"}} {
		tk.RunID, tk.State, tk.Repo = r.ID, "building", "acme/pipes"
		if err := st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	big := store.CheckUsage{CoresAvg: 0.6 * float64(cores-1), MemoryPeak: 1 << 20}
	for check, u := range map[string]store.CheckUsage{"in-stack: make test": big, oneTest: {CoresAvg: 0.1, MemoryPeak: 1 << 20}} {
		if err := st.RecordCheckUsage(ctx, "acme/pipes", check, u); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "afm.db")
	run, hub := runCheckQueue(st, r, path, nil, nil), runCheckQueue(st, r, path, nil, nil)
	gate, err := run.AdmitCheck(ctx, "DEV-0", "in-stack: make test")
	if err != nil {
		t.Fatal(err)
	}
	pr := admitLater(ctx, t, run, "DEV-1", "in-stack: make test")
	// The hub asks once DEV-1 waits: asking before, its test would fit and
	// rightly start.
	waitForRoomNote(t, st, r.ID, "DEV-1", "cores")
	one := admitLater(ctx, t, hub, "DEV-2", "test TestSave")
	waitForRoomNote(t, st, r.ID, "DEV-2", "DEV-1's in-stack: make test goes first")
	gate(ctx, sandbox.CheckRun{})
	(<-pr)(ctx, sandbox.CheckRun{})
	(<-one)(ctx, sandbox.CheckRun{})
}

// admitLater asks a to admit key's check, handing back its release once
// admitted.
func admitLater(ctx context.Context, t *testing.T, a sandbox.Admitter, key, check string) chan func(context.Context, sandbox.CheckRun) {
	t.Helper()
	got := make(chan func(context.Context, sandbox.CheckRun), 1)
	go func() {
		done, err := a.AdmitCheck(ctx, key, check)
		if err != nil {
			t.Error(err)
			done = func(context.Context, sandbox.CheckRun) {}
		}
		got <- done
	}()
	return got
}
