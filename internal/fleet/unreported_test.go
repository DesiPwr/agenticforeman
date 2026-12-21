package fleet

import (
	"context"
	"errors"
	"testing"
	"time"

	cdesk "github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// unreportedRig is ann-mbp online, the conductor's desk on the test's
// clock, and a watch that takes leases back through the desk.
func unreportedRig(t *testing.T) (*rig, *cdesk.Desk, *Watcher) {
	t.Helper()
	r := newRig(t)
	r.checkIn()
	d := newDesk(r.st, r.clock.Now)
	w := New(Config{Store: r.st, Reclaim: d, Now: r.clock.Now})
	return r, d, w
}

// heartbeat is ann-mbp's check-in holding leases.
func heartbeat(r *rig, leases ...string) workerproto.Heartbeat {
	return workerproto.Heartbeat{Machine: "ann-mbp", At: r.clock.Now(), Leases: leases}
}

// A worker killed and restarted inside the timeout, or one whose grant
// or result was lost in a short drop, checks in without a lease the
// conductor still records as its own. Past the grace for a grant on its
// way the lease is taken back, so the build waiting on it ends and the
// ticket is placed again rather than waiting forever, while the worker
// stays online.
func TestALeaseItsWorkerNoLongerReportsIsTakenBack(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	out := handed(ctx, d, g)
	got := work(t, d)
	checkIn := func(leases ...string) {
		t.Helper()
		if _, err := w.CheckIn(ctx, heartbeat(r, leases...)); err != nil {
			t.Fatal(err)
		}
	}
	checkIn(got.Lease)
	r.clock.Add(time.Minute)
	checkIn(got.Lease)
	select {
	case o := <-out:
		t.Fatalf("a lease its worker reports ended the hand: %v", o.err)
	default:
	}
	checkIn()
	select {
	case o := <-out:
		if !errors.Is(o.err, cdesk.ErrLeaseRevoked) {
			t.Fatalf("hand = %v; want taken back", o.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a lease its worker stopped reporting was never taken back")
	}
	if l, _ := r.st.GetMachineLease(ctx, got.Lease); l.RevokedAt.IsZero() {
		t.Error("the lease is still live")
	}
	if n := r.history(HistoryTookBack); n != 1 {
		t.Errorf("work taken back entries = %d; want 1", n)
	}
	if r.state() != store.MachineOnline {
		t.Errorf("state = %s; want online, as the worker still checks in", r.state())
	}
}

// A grant the worker has just taken may be missing from a check-in sent
// before the grant reached it: within the grace it is kept.
func TestALeaseJustTakenIsKeptThoughNotYetReported(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	out := handed(ctx, d, g)
	got := work(t, d)
	r.clock.Add(DefaultGrace - time.Second)
	if _, err := w.CheckIn(ctx, heartbeat(r)); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.st.GetMachineLease(ctx, got.Lease); !l.RevokedAt.IsZero() {
		t.Fatalf("a lease taken %s ago was taken back: %s", DefaultGrace-time.Second, l.RevokedWhy)
	}
	select {
	case o := <-out:
		t.Fatalf("hand ended: %v", o.err)
	default:
	}
}

// A grant still waiting at the desk for the worker to ask for it is not
// the worker's to report yet, however long it waits.
func TestALeaseNotYetTakenIsNotTakenBack(t *testing.T) {
	t.Parallel()
	r, d, w := unreportedRig(t)
	ctx := context.Background()
	g := grant()
	g.Run = r.run
	_ = handed(ctx, d, g)
	queuedLease(t, r.st, d)
	r.clock.Add(10 * DefaultGrace)
	if _, err := w.CheckIn(ctx, heartbeat(r)); err != nil {
		t.Fatal(err)
	}
	if ls, _ := r.st.LiveMachineLeases(ctx, r.ann.ID); len(ls) != 1 {
		t.Errorf("live leases = %d; want the queued one kept", len(ls))
	}
}
