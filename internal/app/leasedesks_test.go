package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/conductor"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// deskRig is a server's desk over its store, with one online worker box
// approved for o/api, the watch over it taking leases back through the
// desk as serve wires it, on a clock well past every grant's grace.
type deskRig struct {
	st    *store.Store
	desk  *conductor.Desk
	run   store.Run
	watch *fleet.Watcher
}

func newDeskRig(t *testing.T) deskRig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "afm.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-474", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMachine(ctx, store.Machine{Name: "box", State: store.MachineOnline, SlotsOffered: 2, SlotsAllowed: 2,
		ReposOffered: []string{"o/api"}, ReposAllowed: []string{"o/api"}}); err != nil {
		t.Fatal(err)
	}
	desk := conductor.New(st, conductor.Config{Eligible: conductorEligible, Poll: 10 * time.Millisecond})
	later := time.Now().Add(time.Hour)
	watch := fleet.New(fleet.Config{Store: st, Now: func() time.Time { return later },
		Reclaim: desk})
	return deskRig{st: st, desk: desk, run: run, watch: watch}
}

// place starts building DEV-91 on box as the scheduler does, through the
// run's Workers, and waits for its grant to be queued.
func (r deskRig) place(t *testing.T) (string, <-chan error) {
	t.Helper()
	ctx := context.Background()
	out := make(chan error, 1)
	rw := r.desk.ForRun(conductor.Run{ID: r.run.ID, Repo: "o/api", Remote: "unused", Base: "main"})
	go func() {
		_, err := rw.BuildOrdered(ctx, "box", tracker.Ticket{Key: "DEV-91", Title: "Widgets"}, scheduler.WorkOrder{})
		out <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if l, err := r.st.LiveMachineLease(ctx, "DEV-91"); err == nil && r.desk.Knows(l.ID) {
			return l.ID, out
		}
	}
	t.Fatal("DEV-91 was never granted to box")
	return "", nil
}

func (r deskRig) checkIn(t *testing.T, leases ...string) {
	t.Helper()
	if _, err := r.watch.CheckIn(context.Background(), workerproto.Heartbeat{Machine: "box", Leases: leases}); err != nil {
		t.Fatal(err)
	}
}

func (r deskRig) ask(t *testing.T) *workerproto.WorkGrant {
	t.Helper()
	g, err := r.desk.Work(context.Background(), "box", &workerproto.WorkRequest{Machine: "box", Slots: 1})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// A ticket placed on a worker the way the scheduler does reaches
// the worker on its next ask, even when the worker checks in first, past
// the grace: the watch asks the desk that holds the grant, which knows the
// worker never took it, so it keeps it. Before, the watch asked only the
// other desk, took the grant back as one it "cannot tell" about, and the
// ticket stalled.
func TestATicketPlacedOnAWorkerReachesItsNextAskPastTheWatch(t *testing.T) {
	t.Parallel()
	r := newDeskRig(t)
	lease, done := r.place(t)
	r.checkIn(t)
	if l, err := r.st.GetMachineLease(context.Background(), lease); err != nil || !l.RevokedAt.IsZero() {
		t.Fatalf("lease = %+v, %v; want it live while box has not asked yet", l, err)
	}
	g := r.ask(t)
	if g == nil || g.Lease != lease || g.Ticket.Key != "DEV-91" {
		t.Fatalf("box's next ask got %+v; want DEV-91's grant", g)
	}
	select {
	case err := <-done:
		t.Fatalf("the build ended before box built it: %v", err)
	default:
	}
}

// A grant the worker took but never named in a check-in goes back
// in its queue once; once the worker names it, a later
// check-in without it takes it back saying it had started the build, and
// the build ends taken back for the scheduler to place again.
func TestTheWatchRequeuesAndTakesBackTheConductorsGrants(t *testing.T) {
	t.Parallel()
	r := newDeskRig(t)
	lease, done := r.place(t)
	r.ask(t)
	r.checkIn(t)
	if g := r.ask(t); g == nil || g.Lease != lease {
		t.Fatalf("box's next ask got %+v; want the requeued grant %s", g, lease)
	}
	r.checkIn(t, lease)
	r.checkIn(t)
	select {
	case err := <-done:
		if !errors.Is(err, scheduler.ErrTakenBack) || !strings.Contains(err.Error(), "the worker had started the build") {
			t.Errorf("build = %v; want taken back, saying the worker had started the build", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a build box stopped naming was never taken back")
	}
}
