package fleet

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// clock is a test's time, moved on by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// reclaimer records each lease taken back, and takes it back in the store
// as the conductor's desk does.
type reclaimer struct {
	st *store.Store

	mu    sync.Mutex
	taken []string
}

func (r *reclaimer) Revoke(ctx context.Context, lease, why string) error {
	r.mu.Lock()
	r.taken = append(r.taken, lease)
	r.mu.Unlock()
	return r.st.RevokeMachineLease(ctx, lease, why) //nolint:wrapcheck // a test double
}

func (r *reclaimer) Taken() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.taken...)
}

// rig is a conductor's record with one approved machine, ann-mbp, a run,
// and a watcher over them.
type rig struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	clock *clock
	rec   *reclaimer
	w     *Watcher
	run   int64
	ann   store.Machine
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-104", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	ann, err := st.CreateMachine(ctx, store.Machine{Name: "ann-mbp", Owner: "ann", State: store.MachineApproved, SlotsAllowed: 2})
	if err != nil {
		t.Fatal(err)
	}
	c := newClock()
	rec := &reclaimer{st: st}
	w := New(Config{Store: st, Reclaim: rec, Now: c.Now})
	return &rig{t: t, ctx: ctx, st: st, clock: c, rec: rec, w: w, run: run.ID, ann: ann}
}

// checkIn sends ann-mbp's heartbeat holding leases.
func (r *rig) checkIn(leases ...string) workerproto.CheckInAnswer {
	r.t.Helper()
	ans, err := r.w.CheckIn(r.ctx, workerproto.Heartbeat{Machine: "ann-mbp", At: r.clock.Now(), Leases: leases})
	if err != nil {
		r.t.Fatal(err)
	}
	return ans
}

// grant leases ticket to ann-mbp.
func (r *rig) grant(ticket string) store.MachineLease {
	r.t.Helper()
	l, err := r.st.GrantMachineLease(r.ctx, store.MachineLease{RunID: r.run, Ticket: ticket, MachineID: r.ann.ID})
	if err != nil {
		r.t.Fatal(err)
	}
	return l
}

// sweep runs one sweep.
func (r *rig) sweep() {
	r.t.Helper()
	if err := r.w.Sweep(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

// state is ann-mbp's state.
func (r *rig) state() string {
	r.t.Helper()
	m, err := r.st.GetMachine(r.ctx, r.ann.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return m.State
}

// history is how many of ann-mbp's history entries say what.
func (r *rig) history(what string) int {
	r.t.Helper()
	hs, err := r.st.ListMachineHistory(r.ctx, r.ann.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, h := range hs {
		if h.What == what {
			n++
		}
	}
	return n
}

// notices are the operator's notices about machines now.
func (r *rig) notices() []Notice {
	r.t.Helper()
	ns, err := r.w.Notices(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return ns
}
