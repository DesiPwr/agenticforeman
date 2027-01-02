package capacity

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// stackAsk is an ask of key's check in its stack.
func stackAsk(id, machine, key, check string) CheckAsk {
	a := ask(id, machine, key, check)
	a.Stack = "afm7-" + strings.ToLower(key)
	return a
}

// setRoom is machine's room from now on: 32 cores, free of Docker's memory
// and what the running checks use.
func (r *queueRig) setRoom(machine string, free int64, used ...RunningMemory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rooms[machine] = MachineRoom{Cores: 32, DockerFree: free, Checks: used}
}

// What a running check uses is not free in Docker's reading, so it holds
// only what it may still grow by: 36.4 GiB free held a second check of a
// 17.1 GiB peak while the first, of the same peak, already used 12.9.
func TestCheckQueueCountsARunningChecksMemoryOnce(t *testing.T) {
	t.Parallel()
	for _, machine := range []string{"conductor", "worker-1"} {
		r := newRig()
		const big, other, free, using = 17510 * mib, 12595 * mib, 37274 * mib, 13210 * mib
		r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 2, MemoryPeak: big}
		r.uses["acme/pipes make e2e"] = CheckUse{CoresAvg: 2, MemoryPeak: other}
		q := r.queue("conductor", nil)
		r.setRoom(machine, free+using)
		mustTry(t, q, stackAsk("a", machine, "DEV-1", "make test"), true)
		mustTry(t, q, stackAsk("b", machine, "DEV-2", "make e2e"), true)

		r.setRoom(machine, free)
		why := mustTry(t, q, stackAsk("c", machine, "DEV-3", "make test"), false)
		if want := "it needs 17.1 GiB of Docker's memory and 36.4 GiB is free, of which the running checks may still take 29.4 GiB"; !strings.Contains(why, want) {
			t.Errorf("%s: why = %q; want %q while nothing says what they use", machine, why, want)
		}
		r.setRoom(machine, free, RunningMemory{Stack: "afm7-dev-1", Used: using})
		mustTry(t, q, stackAsk("c", machine, "DEV-3", "make test"), true)
	}
}

// What another server on the machine runs is counted once too, and at its
// whole peak when that server is too old to say which stack it runs in.
func TestCheckQueueCountsAnotherServersCheckOnce(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		stack string
		want  bool
	}{
		"named":             {"afm7-dev-1", true},
		"an older server's": {"", false},
	} {
		path := filepath.Join(t.TempDir(), "checks.json")
		r := newRig()
		r.uses["acme/pipes make test"] = CheckUse{CoresAvg: 2, MemoryPeak: 10 * gib}
		theirs, mine := r.queue("mac", &Ledger{Path: path, Owner: "theirs"}), r.queue("mac", &Ledger{Path: path, Owner: "mine"})
		r.setRoom("mac", 24*gib)
		a := ask("a", "mac", "DEV-1", "make test")
		a.Stack = tt.stack
		mustTry(t, theirs, a, true)
		r.setRoom("mac", 16*gib, RunningMemory{Stack: "afm7-dev-1", Used: 8 * gib})
		ok, why := mine.Try(context.Background(), stackAsk("b", "mac", "DEV-2", "make test"))
		if ok != tt.want {
			t.Errorf("%s: admitted = %v (%s); want %v", name, ok, why, tt.want)
		}
	}
}

func TestStillToTake(t *testing.T) {
	t.Parallel()
	check := func(stack string, peak int64) runningCheck {
		return runningCheck{stack: stack, use: CheckUse{CoresAvg: 1, MemoryPeak: peak * gib}}
	}
	using := func(stack string, used int64) RunningMemory { return RunningMemory{Stack: stack, Used: used * gib} }
	for _, tt := range []struct {
		name    string
		running []runningCheck
		used    []RunningMemory
		want    int64
	}{
		{"one just started holds its whole peak", []runningCheck{check("a", 10)}, nil, 10},
		{"one not grown yet", []runningCheck{check("a", 10)}, []RunningMemory{using("a", 0)}, 10},
		{"one part grown", []runningCheck{check("a", 10)}, []RunningMemory{using("a", 7)}, 3},
		{"one over its peak holds nothing", []runningCheck{check("a", 10)}, []RunningMemory{using("a", 14)}, 0},
		{"one over its peak hides none of another's", []runningCheck{check("a", 10), check("b", 10)},
			[]RunningMemory{using("a", 18), using("b", 1)}, 9},
		{"a container of no running check", []runningCheck{check("a", 10)}, []RunningMemory{using("b", 9)}, 10},
		{"a check and a container of no known stack", []runningCheck{check("", 10)}, []RunningMemory{using("", 9)}, 10},
		{"two of one stack hold the most they could", []runningCheck{check("a", 1), check("a", 10)},
			[]RunningMemory{using("a", 9), using("a", 0)}, 10},
		{"two of one stack, one not listed yet", []runningCheck{check("a", 10), check("a", 4)}, []RunningMemory{using("a", 3)}, 11},
	} {
		if got := stillToTake(tt.running, tt.used); got != tt.want*gib {
			t.Errorf("%s: %d; want %d GiB", tt.name, got, tt.want)
		}
	}
}
