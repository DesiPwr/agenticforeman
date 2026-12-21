package fleet

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// An approved machine's first check-in brings it online and keeps when.
func TestACheckInBringsAMachineOnline(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.checkIn()
	m, _ := r.st.GetMachine(r.ctx, r.ann.ID)
	if m.State != store.MachineOnline || !m.LastSeen.Equal(r.clock.Now()) {
		t.Errorf("after a check-in = %s, last seen %s; want online, seen %s", m.State, m.LastSeen, r.clock.Now())
	}
	if r.history(HistoryOnline) != 1 {
		t.Errorf("history has %d online entries; want 1", r.history(HistoryOnline))
	}
}

// A drop shorter than the timeout changes nothing: no state, no notice, no
// lease taken back.
func TestADropShorterThanTheTimeoutChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l := r.grant("DEV-1")
	r.checkIn(l.ID)
	r.clock.Add(DefaultTimeout - time.Second)
	r.sweep()
	if r.state() != store.MachineOnline || len(r.rec.Taken()) != 0 || len(r.notices()) != 0 {
		t.Fatalf("after %s silent: %s, taken %v, notices %v; want nothing changed", DefaultTimeout-time.Second, r.state(), r.rec.Taken(), r.notices())
	}
	if ans := r.checkIn(l.ID); len(ans.Drop) != 0 {
		t.Errorf("back within the timeout, told to drop %+v", ans.Drop)
	}
}

// Past the timeout the machine is offline, the operator has one notice,
// and each lease it held is taken back, once, however often the sweep runs.
func TestPastTheTimeoutAMachineGoesOfflineOnceAndItsWorkIsTakenBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l1, l2 := r.grant("DEV-1"), r.grant("DEV-2")
	r.checkIn(l1.ID, l2.ID)
	r.clock.Add(DefaultTimeout + time.Second)
	r.sweep()
	r.sweep()
	if r.state() != store.MachineOffline {
		t.Fatalf("state %s; want offline", r.state())
	}
	if got := r.rec.Taken(); !slices.Equal(got, []string{l1.ID, l2.ID}) {
		t.Errorf("taken back %v; want %v", got, []string{l1.ID, l2.ID})
	}
	ns := r.notices()
	if len(ns) != 1 || ns[0].Kind != NoticeOffline || ns[0].Machine != "ann-mbp" {
		t.Fatalf("notices = %+v; want one offline notice for ann-mbp", ns)
	}
	if n := ns[0]; n.Since.IsZero() || !n.LastSeen.Equal(r.clock.Now().Add(-DefaultTimeout-time.Second)) || !slices.Equal(n.Tickets, []string{"DEV-1", "DEV-2"}) || !strings.Contains(n.Why, "2m") {
		t.Errorf("notice = %+v; want since now, naming DEV-1 and DEV-2 and the timeout", n)
	}
	if r.history(HistoryOffline) != 1 || r.history(HistoryTookBack) != 2 {
		t.Errorf("history: %d offline, %d taken back; want 1 and 2", r.history(HistoryOffline), r.history(HistoryTookBack))
	}
}

// A machine that comes back after its work was handed on is told to drop
// each lease taken back, and is online again with the notice cleared.
func TestAReturningMachineIsToldToDropWhatWasTakenBack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l := r.grant("DEV-1")
	r.checkIn(l.ID)
	r.clock.Add(DefaultTimeout + time.Second)
	r.sweep()
	ans := r.checkIn(l.ID, "no-such-lease")
	if r.state() != store.MachineOnline || len(r.notices()) != 0 {
		t.Errorf("back: %s, notices %+v; want online and no notice", r.state(), r.notices())
	}
	if len(ans.Drop) != 2 || ans.Drop[0].Lease != l.ID || ans.Drop[0].Ticket != "DEV-1" || ans.Drop[1].Lease != "no-such-lease" {
		t.Fatalf("drop = %+v; want %s (DEV-1) and the unknown lease", ans.Drop, l.ID)
	}
	if !strings.Contains(ans.Drop[0].Why, "taken back") {
		t.Errorf("why = %q; want it to say the lease was taken back", ans.Drop[0].Why)
	}
}

// A lease another machine holds is not this machine's to keep.
func TestALeaseHeldByAnotherMachineIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	bob, err := r.st.CreateMachine(r.ctx, store.Machine{Name: "bob-mini", State: store.MachineOnline})
	if err != nil {
		t.Fatal(err)
	}
	l, err := r.st.GrantMachineLease(r.ctx, store.MachineLease{RunID: r.run, Ticket: "DEV-9", MachineID: bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if ans := r.checkIn(l.ID); len(ans.Drop) != 1 || !strings.Contains(ans.Drop[0].Why, "bob-mini") {
		t.Errorf("drop = %+v; want the lease dropped as bob-mini's", ans.Drop)
	}
}

// A machine about to sleep says so, and its work is taken back at once.
func TestAnAnnouncedSleepTakesTheWorkBackAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l := r.grant("DEV-1")
	r.checkIn(l.ID)
	if err := r.w.Away(r.ctx, workerproto.GoingAway{Machine: "ann-mbp", Why: "the lid is closing"}); err != nil {
		t.Fatal(err)
	}
	if r.state() != store.MachineOffline || !slices.Equal(r.rec.Taken(), []string{l.ID}) {
		t.Fatalf("after going away: %s, taken %v; want offline and %s taken back", r.state(), r.rec.Taken(), l.ID)
	}
	if ns := r.notices(); len(ns) != 1 || !strings.Contains(ns[0].Why, "the lid is closing") {
		t.Errorf("notices = %+v; want one saying the lid is closing", ns)
	}
}

// A flapping link, up and down ten times within the timeout, raises no
// notice and takes nothing back.
func TestAFlappingLinkWithinTheTimeoutChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	l := r.grant("DEV-1")
	for range 10 {
		r.checkIn(l.ID)
		r.clock.Add(DefaultTimeout / 2)
		r.sweep()
	}
	if r.state() != store.MachineOnline || len(r.rec.Taken()) != 0 || len(r.notices()) != 0 || r.history(HistoryOffline) != 0 {
		t.Errorf("after flapping: %s, taken %v, notices %v; want nothing changed", r.state(), r.rec.Taken(), r.notices())
	}
}

// A machine that may not connect is refused, and one the conductor does not
// know is a miss.
func TestCheckInsFromMachinesThatMayNotConnectAreRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if _, err := r.st.CreateMachine(r.ctx, store.Machine{Name: "eve", State: store.MachineDeclined}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.CheckIn(r.ctx, workerproto.Heartbeat{Machine: "eve"}); !errors.Is(err, ErrRefused) {
		t.Errorf("a declined machine: %v; want ErrRefused", err)
	}
	if err := r.w.Away(r.ctx, workerproto.GoingAway{Machine: "eve"}); !errors.Is(err, ErrRefused) {
		t.Errorf("a declined machine going away: %v; want ErrRefused", err)
	}
	if _, err := r.w.CheckIn(r.ctx, workerproto.Heartbeat{Machine: "nobody"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown machine: %v; want ErrNotFound", err)
	}
}

// A timeout of zero is the default.
func TestTheTimeoutDefaultsToTwoMinutes(t *testing.T) {
	t.Parallel()
	if got := New(Config{}).Timeout(); got != 2*time.Minute {
		t.Errorf("Timeout = %s; want 2m", got)
	}
}
