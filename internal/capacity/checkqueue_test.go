package capacity

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// queueRig is a check queue over fixed rooms and measured uses, recording
// what it noted and what it was told was measured.
type queueRig struct {
	mu       sync.Mutex
	rooms    map[string]MachineRoom
	uses     map[string]CheckUse
	ranks    map[string]Rank
	notes    map[string]string
	recorded map[string]CheckUse
}

func newRig() *queueRig {
	return &queueRig{rooms: map[string]MachineRoom{}, uses: map[string]CheckUse{}, ranks: map[string]Rank{},
		notes: map[string]string{}, recorded: map[string]CheckUse{}}
}

func (r *queueRig) queue(local string, shared *Ledger) *CheckQueue {
	return NewCheckQueue(CheckQueueConfig{
		Local: local, Shared: shared, CoreMargin: 1, MemoryMargin: 512 << 20, Every: 5 * time.Millisecond,
		Room: func(_ context.Context, machine string) (MachineRoom, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.rooms[machine], nil
		},
		Usage: func(_ context.Context, repo, check string) (CheckUse, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			u, ok := r.uses[repo+" "+check]
			return u, ok
		},
		Record: func(_ context.Context, repo, check string, u CheckUse) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.recorded[repo+" "+check] = u
		},
		Rank: func(_ context.Context, a CheckAsk) Rank {
			r.mu.Lock()
			defer r.mu.Unlock()
			if rk, ok := r.ranks[a.Key]; ok {
				return rk
			}
			return Rank{Order: 99}
		},
		Note: func(_ context.Context, a CheckAsk, reason string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.notes[a.Key] = reason
		},
	})
}

func (r *queueRig) note(key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notes[key]
}

func ask(id, machine, key, check string) CheckAsk {
	return CheckAsk{ID: id, Machine: machine, Repo: "acme/pipes", Key: key, Check: check}
}

func mustTry(t *testing.T, q *CheckQueue, a CheckAsk, want bool) string {
	t.Helper()
	ok, why := q.Try(context.Background(), a)
	if ok != want {
		t.Fatalf("Try(%s %s on %s) = %v (%s); want %v", a.Key, a.Check, a.Machine, ok, why, want)
	}
	return why
}

// A check whose measured cores do not fit beside the running ones, under
// the machine's cores less the margin, waits until one ends, on the
// conductor's machine and on a worker alike.
func TestCheckQueueAdmitsByCores(t *testing.T) {
	t.Parallel()
	for _, machine := range []string{"conductor", "worker-1"} {
		r := newRig()
		r.rooms[machine] = MachineRoom{Cores: 8, DockerFree: 64 << 30}
		r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 3, CoresPeak: 4, MemoryPeak: 1 << 30}
		q := r.queue("conductor", nil)
		mustTry(t, q, ask("a", machine, "DEV-1", "make test"), true)
		mustTry(t, q, ask("b", machine, "DEV-2", "make test"), true)
		why := mustTry(t, q, ask("c", machine, "DEV-3", "make test"), false)
		if !strings.Contains(why, "waits for room on "+machine+" to run make test") || !strings.Contains(why, "cores") {
			t.Errorf("%s: why = %q; want it to say it waits for room on the machine, by cores", machine, why)
		}
		q.Done(context.Background(), "a", CheckUse{})
		mustTry(t, q, ask("c", machine, "DEV-3", "make test"), true)
	}
}

// A check whose measured memory peak does not fit in the machine's free
// Docker memory, less what the running checks were measured to peak at and
// the margin, waits until one ends.
func TestCheckQueueAdmitsByMemory(t *testing.T) {
	t.Parallel()
	for _, machine := range []string{"conductor", "worker-1"} {
		r := newRig()
		r.rooms[machine] = MachineRoom{Cores: 32, DockerFree: 5 << 30}
		r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 1, CoresPeak: 1, MemoryPeak: 2 << 30}
		q := r.queue("conductor", nil)
		mustTry(t, q, ask("a", machine, "DEV-1", "make test"), true)
		mustTry(t, q, ask("b", machine, "DEV-2", "make test"), true)
		why := mustTry(t, q, ask("c", machine, "DEV-3", "make test"), false)
		if !strings.Contains(why, "Docker") {
			t.Errorf("%s: why = %q; want it to say Docker's memory holds it", machine, why)
		}
		q.Done(context.Background(), "b", CheckUse{})
		mustTry(t, q, ask("c", machine, "DEV-3", "make test"), true)
	}
}

// A check alone on its machine that needs more memory than Docker has free
// still waits: nothing afm runs there would make room by starting it.
func TestCheckQueueHoldsACheckDockerHasNoRoomFor(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 8, DockerFree: 1 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 1, MemoryPeak: 2 << 30}
	q := r.queue("conductor", nil)
	mustTry(t, q, ask("a", "conductor", "DEV-1", "make test"), false)
	r.mu.Lock()
	r.rooms["conductor"] = MachineRoom{Cores: 8, DockerFree: 4 << 30}
	r.mu.Unlock()
	mustTry(t, q, ask("a", "conductor", "DEV-1", "make test"), true)
}

// Checks on one machine are not held by checks on another.
func TestCheckQueueKeepsEachMachineApart(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 4, DockerFree: 8 << 30}
	r.rooms["worker-1"] = MachineRoom{Cores: 4, DockerFree: 8 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 3, MemoryPeak: 1 << 30}
	q := r.queue("conductor", nil)
	mustTry(t, q, ask("a", "conductor", "DEV-1", "make test"), true)
	mustTry(t, q, ask("b", "worker-1", "DEV-2", "make test"), true)
}

// With no measurement yet, a check runs alone on its machine: it waits for
// the running ones to end, and nothing else starts beside it. What it
// measured is recorded, and the next run of it is admitted by that.
func TestCheckQueueRunsAnUnmeasuredCheckAlone(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 16, DockerFree: 32 << 30}
	r.uses["acme/pipes make lint"] = CheckUse{CoresAvg: 1, MemoryPeak: 256 << 20}
	q := r.queue("conductor", nil)
	mustTry(t, q, ask("lint", "conductor", "DEV-1", "make lint"), true)
	why := mustTry(t, q, ask("new", "conductor", "DEV-2", "make e2e"), false)
	if !strings.Contains(why, "first") {
		t.Errorf("why = %q; want it to say the check has no measurement and runs alone the first time", why)
	}
	q.Done(context.Background(), "lint", CheckUse{CoresAvg: 1, MemoryPeak: 200 << 20})
	mustTry(t, q, ask("new", "conductor", "DEV-2", "make e2e"), true)
	mustTry(t, q, ask("lint2", "conductor", "DEV-3", "make lint"), false)
	measured := CheckUse{CoresAvg: 2, CoresPeak: 3, MemoryPeak: 1 << 30}
	q.Done(context.Background(), "new", measured)
	r.mu.Lock()
	got := r.recorded["acme/pipes make e2e"]
	r.uses["acme/pipes make e2e"] = got
	r.mu.Unlock()
	if got != measured {
		t.Fatalf("recorded = %+v; want what the check measured, %+v", got, measured)
	}
	mustTry(t, q, ask("lint2", "conductor", "DEV-3", "make lint"), true)
	mustTry(t, q, ask("e2e2", "conductor", "DEV-4", "make e2e"), true)
}

// Waiting checks start in priority order: a ticket with an open pull
// request first, then the run's build order; one behind the head waits
// even when it would fit.
func TestCheckQueueStartsWaitingChecksInPriorityOrder(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.ranks["DEV-9"] = Rank{OpenPR: true, Order: 9}
	r.ranks["DEV-2"] = Rank{Order: 2}
	r.ranks["DEV-5"] = Rank{Order: 5}
	q := r.queue("conductor", nil)
	mustTry(t, q, ask("first", "conductor", "DEV-1", "make e2e"), true) // unmeasured: alone
	for _, a := range []CheckAsk{ask("five", "conductor", "DEV-5", "make test"), ask("two", "conductor", "DEV-2", "make test"),
		ask("nine", "conductor", "DEV-9", "make test")} {
		mustTry(t, q, a, false)
	}
	q.Done(context.Background(), "first", CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30})
	r.mu.Lock()
	r.uses["acme/pipes make e2e"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.mu.Unlock()
	mustTry(t, q, ask("five", "conductor", "DEV-5", "make test"), false)
	mustTry(t, q, ask("two", "conductor", "DEV-2", "make test"), false)
	mustTry(t, q, ask("nine", "conductor", "DEV-9", "make test"), true)
	mustTry(t, q, ask("five", "conductor", "DEV-5", "make test"), false)
	mustTry(t, q, ask("two", "conductor", "DEV-2", "make test"), false) // 4 + 4 > 8 - 1
	q.Done(context.Background(), "nine", CheckUse{})
	mustTry(t, q, ask("five", "conductor", "DEV-5", "make test"), false)
	mustTry(t, q, ask("two", "conductor", "DEV-2", "make test"), true)
	mustTry(t, q, ask("five", "conductor", "DEV-5", "make test"), false)
	q.Done(context.Background(), "two", CheckUse{})
	mustTry(t, q, ask("five", "conductor", "DEV-5", "make test"), true)
}

func TestCheckQueueAgesWaitingChecks(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"local", "shared"} {
		for _, tc := range []struct {
			name     string
			wait     time.Duration
			newDelay time.Duration
			oldFirst bool
		}{
			{"before threshold", 10*time.Minute - time.Nanosecond, time.Minute, false},
			{"at threshold", 10 * time.Minute, time.Minute, true},
			{"both aged", 11 * time.Minute, time.Minute, true},
			{"equal age", 10 * time.Minute, 0, true},
		} {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				testAgedCheckOrder(t, scope == "shared", tc.wait, tc.newDelay, tc.oldFirst)
			})
		}
	}
}

func testAgedCheckOrder(t *testing.T, shared bool, wait, newDelay time.Duration, oldFirst bool) {
	t.Helper()
	ctx := context.Background()
	r := newRig()
	r.rooms["mac"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.ranks["DEV-9"] = Rank{Order: 9}
	r.ranks["DEV-1"] = Rank{OpenPR: true, Order: 1}
	oldQueue := r.queue("mac", nil)
	newQueue := oldQueue
	if shared {
		path := filepath.Join(t.TempDir(), "checks.json")
		oldQueue = r.queue("mac", &Ledger{Path: path, Owner: "a-old"})
		newQueue = r.queue("mac", &Ledger{Path: path, Owner: "b-new"})
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := start
	oldQueue.cfg.Now = func() time.Time { return now }
	newQueue.cfg.Now = oldQueue.cfg.Now
	old := ask("old", "mac", "DEV-9", "make test")
	newer := ask("new", "mac", "DEV-1", "make test")
	mustTry(t, oldQueue, ask("gate", "mac", "DEV-0", "make test"), true)
	mustTry(t, oldQueue, old, false)
	now = start.Add(newDelay)
	mustTry(t, newQueue, newer, false)
	now = start.Add(wait)
	if oldFirst {
		if why := mustTry(t, oldQueue, old, false); !strings.Contains(why, "cores") {
			t.Errorf("aged check waits for capacity, not rank: %s", why)
		}
	}
	oldQueue.Done(ctx, "gate", CheckUse{})
	if oldFirst {
		mustTry(t, newQueue, newer, false)
		mustTry(t, oldQueue, old, true)
		oldQueue.Done(ctx, old.ID, CheckUse{})
		mustTry(t, newQueue, newer, true)
		return
	}
	mustTry(t, oldQueue, old, false)
	mustTry(t, newQueue, newer, true)
	newQueue.Done(ctx, newer.ID, CheckUse{})
	mustTry(t, oldQueue, old, true)
}

func TestCheckQueueAgesPollingWorkerButNotAnAbandonedAsk(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["worker"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.ranks["DEV-1"] = Rank{OpenPR: true, Order: 1}
	r.ranks["DEV-2"] = Rank{Order: 2}
	r.ranks["DEV-9"] = Rank{Order: 9}
	q := r.queue("conductor", nil)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q.cfg.Now = func() time.Time { return now }
	ctx := context.Background()
	polling := ask("polling", "worker", "DEV-9", "make test")
	newer := ask("new", "worker", "DEV-1", "make test")
	mustTry(t, q, ask("gate", "worker", "DEV-0", "make test"), true)
	mustTry(t, q, ask("abandoned", "worker", "DEV-2", "make test"), false)
	mustTry(t, q, polling, false)
	for range 10 {
		now = now.Add(time.Minute)
		mustTry(t, q, polling, false)
	}
	mustTry(t, q, newer, false)
	q.Done(ctx, "gate", CheckUse{})
	mustTry(t, q, newer, false)
	mustTry(t, q, polling, true)
	q.Done(ctx, polling.ID, CheckUse{})
	mustTry(t, q, newer, true)
}

func TestCheckQueueDoesNotAgeUnknownLedgerTimes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, since := range []time.Time{{}, now.Add(time.Minute)} {
		path := filepath.Join(t.TempDir(), "checks.json")
		other := &Ledger{Path: path, Owner: "other"}
		ctx := context.Background()
		if err := other.Turn(ctx, LedgerEntry{ID: "missing", Key: "DEV-9", Check: "make test", Order: 9, Since: since},
			func(_, _ []LedgerEntry) bool { return false }); err != nil {
			t.Fatal(err)
		}
		r := newRig()
		r.rooms["mac"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
		r.ranks["DEV-1"] = Rank{OpenPR: true, Order: 1}
		q := r.queue("mac", &Ledger{Path: path, Owner: "here"})
		q.cfg.Now = func() time.Time { return now }
		mustTry(t, q, ask("new", "mac", "DEV-1", "make test"), true)
	}
}

// Admit blocks until the check is admitted, saying on its ticket that it
// waits for room and clearing that once it starts; the release records
// what the check measured.
func TestCheckQueueAdmitWaitsAndNotesTheTicket(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	q := r.queue("conductor", nil)
	ctx := context.Background()
	first, err := q.Admit(ctx, ask("", "conductor", "DEV-1", "make test"))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan Release, 1)
	go func() {
		rel, err := q.Admit(ctx, ask("", "conductor", "DEV-2", "make test"))
		if err != nil {
			t.Error(err)
		}
		got <- rel
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(r.note("DEV-2"), "waits for room on conductor to run make test") {
		if time.Now().After(deadline) {
			t.Fatalf("note = %q; want the ticket to say it waits for room", r.note("DEV-2"))
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-got:
		t.Fatal("the second check started beside an unmeasured one")
	default:
	}
	first(ctx, CheckUse{CoresAvg: 1, MemoryPeak: 1 << 20})
	second := <-got
	if n := r.note("DEV-2"); n != "" {
		t.Errorf("note after start = %q; want it cleared", n)
	}
	second(ctx, CheckUse{})
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recorded["acme/pipes make test"].CoresAvg != 1 {
		t.Errorf("recorded = %+v; want the first check's measurement", r.recorded)
	}
}

// A check whose context ends while it waits leaves the queue, so it holds
// no place in front of the others.
func TestCheckQueueAdmitGivesUpWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	r := newRig()
	r.rooms["conductor"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.ranks["DEV-1"] = Rank{OpenPR: true}
	q := r.queue("conductor", nil)
	mustTry(t, q, ask("run", "conductor", "DEV-0", "make e2e"), true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := q.Admit(ctx, ask("", "conductor", "DEV-1", "make test")); err == nil {
		t.Fatal("Admit returned with no room and its context ended")
	}
	q.Done(context.Background(), "run", CheckUse{})
	mustTry(t, q, ask("later", "conductor", "DEV-3", "make test"), true)
}

// Two afm servers on one machine see each other's admitted checks through
// the lock file under the afm home, so together they never admit more
// than fits; a server that ends leaves none of its checks behind.
func TestCheckQueueTwoServersOnOneMachineShareTheirChecks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "capacity", "checks.json")
	r := newRig()
	r.rooms["mac"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	personal := r.queue("mac", &Ledger{Path: path, Owner: "personal"})
	org := r.queue("mac", &Ledger{Path: path, Owner: "org"})
	mustTry(t, personal, ask("p1", "mac", "DEV-1", "make test"), true)
	why := mustTry(t, org, ask("o1", "mac", "XY-1", "make test"), false)
	if !strings.Contains(why, "cores") {
		t.Errorf("why = %q; want the other server's check to count against the cores", why)
	}
	mustTry(t, org, ask("o2", "mac", "XY-2", "make e2e"), false)
	personal.Done(context.Background(), "p1", CheckUse{})
	mustTry(t, org, ask("o1", "mac", "XY-1", "make test"), true)
	mustTry(t, personal, ask("p2", "mac", "DEV-2", "make e2e"), false) // unmeasured: waits for org's
	org.Done(context.Background(), "o1", CheckUse{})
	org.Forget(context.Background(), "o2")
	mustTry(t, personal, ask("p2", "mac", "DEV-2", "make e2e"), true)
	mustTry(t, org, ask("o3", "mac", "XY-3", "make test"), false)
}

// Waiting checks start in priority order whichever queue on the machine
// they wait in, as the run's queue and each agent's hub keep their own: a
// small check from another queue never starts ahead of a waiting one that
// goes first, and once that starts the small one follows.
func TestCheckQueueQueuesOnOneMachineKeepOnePriorityOrder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "capacity", "checks.json")
	r := newRig()
	r.rooms["mac"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.uses["acme/pipes one test"] = CheckUse{CoresAvg: 1, MemoryPeak: 1 << 20}
	r.ranks["DEV-1"] = Rank{OpenPR: true, Order: 1}
	r.ranks["DEV-2"] = Rank{Order: 2}
	run := r.queue("mac", &Ledger{Path: path, Owner: "run"})
	hub := r.queue("mac", &Ledger{Path: path, Owner: "hub DEV-2"})
	mustTry(t, run, ask("gate", "mac", "DEV-0", "make test"), true)
	mustTry(t, run, ask("pr", "mac", "DEV-1", "make test"), false) // 4 + 4 > 8 - 1
	why := mustTry(t, hub, ask("one", "mac", "DEV-2", "one test"), false)
	if !strings.Contains(why, "DEV-1's make test goes first") {
		t.Errorf("why = %q; want the hub's test behind the run's check with an open pull request", why)
	}
	run.Done(context.Background(), "gate", CheckUse{})
	mustTry(t, hub, ask("one", "mac", "DEV-2", "one test"), false)
	mustTry(t, run, ask("pr", "mac", "DEV-1", "make test"), true)
	mustTry(t, hub, ask("one", "mac", "DEV-2", "one test"), true) // 4 + 1 <= 8 - 1
}

// A waiting check that leaves its queue, as when its run_check gives up,
// holds no place in front of another queue's checks.
func TestCheckQueueAForgottenCheckLeavesTheOtherQueuesOrder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "capacity", "checks.json")
	r := newRig()
	r.rooms["mac"] = MachineRoom{Cores: 8, DockerFree: 32 << 30}
	r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 4, MemoryPeak: 1 << 30}
	r.uses["acme/pipes one test"] = CheckUse{CoresAvg: 1, MemoryPeak: 1 << 20}
	r.ranks["DEV-1"] = Rank{OpenPR: true, Order: 1}
	run := r.queue("mac", &Ledger{Path: path, Owner: "run"})
	hub := r.queue("mac", &Ledger{Path: path, Owner: "hub DEV-2"})
	mustTry(t, run, ask("gate", "mac", "DEV-0", "make test"), true)
	mustTry(t, run, ask("pr", "mac", "DEV-1", "make test"), false)
	mustTry(t, hub, ask("one", "mac", "DEV-2", "one test"), false)
	run.Forget(context.Background(), "pr")
	mustTry(t, hub, ask("one", "mac", "DEV-2", "one test"), true)
}

// A waiting check its queue stopped asking for, as when its server hung,
// holds no place in front of the others for long.
func TestLedgerDropsAWaitingCheckNobodyAsksFor(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "checks.json")
	ctx := context.Background()
	gone := &Ledger{Path: path, Owner: "gone", Stale: time.Millisecond}
	if err := gone.Turn(ctx, LedgerEntry{ID: "x", Key: "DEV-1", Check: "make test", OpenPR: true},
		func(_, _ []LedgerEntry) bool { return false }); err != nil {
		t.Fatal(err)
	}
	// The entry goes stale: the sleep is the time under test.
	time.Sleep(20 * time.Millisecond)
	live := &Ledger{Path: path, Owner: "here", Stale: time.Millisecond}
	var waiting []LedgerEntry
	if err := live.Turn(ctx, LedgerEntry{ID: "y"}, func(_, w []LedgerEntry) bool { waiting = w; return false }); err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 0 {
		t.Errorf("waiting = %+v; want the stale entry dropped", waiting)
	}
}

// An entry a server left in the lock file when its process died is dropped
// when the next server reads the file.
func TestLedgerDropsADeadServersEntries(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "checks.json")
	ctx := context.Background()
	dead := &Ledger{Path: path, Owner: "gone", pid: 1 << 30}
	if err := dead.Turn(ctx, LedgerEntry{ID: "x", Key: "DEV-1", Check: "make test", CoresAvg: 4},
		func(_, _ []LedgerEntry) bool { return true }); err != nil {
		t.Fatal(err)
	}
	live := &Ledger{Path: path, Owner: "here"}
	var seen []LedgerEntry
	if err := live.Turn(ctx, LedgerEntry{ID: "y"}, func(running, _ []LedgerEntry) bool { seen = running; return false }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Errorf("others = %+v; want the dead process's entry dropped", seen)
	}
}
