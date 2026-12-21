package conductor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// waitUntil waits for ok, failing t after five seconds.
func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

// noLiveLease fails t when DEV-7 still has a live lease or a holder, and
// checks it can be leased again.
func noLiveLease(t *testing.T, f fixture) {
	t.Helper()
	ctx := context.Background()
	if l, err := f.st.LiveMachineLease(ctx, "DEV-7"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DEV-7 still has live lease %+v (%v); want it taken back", l, err)
	}
	if m, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Errorf("Holds = %s; want nobody", m)
	}
	m, err := f.st.MachineByName(ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.GrantMachineLease(ctx, store.MachineLease{RunID: f.run.ID, Ticket: "DEV-7", MachineID: m.ID}); err != nil {
		t.Errorf("DEV-7 cannot be leased again: %v", err)
	}
}

// A build that ends without a pull request takes its lease back, whichever
// way it ends, so the ticket can be built again and has no holder.
func TestABuildThatEndsWithoutAPullRequestEndsItsLease(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, f fixture, g *workerproto.WorkGrant){
		"failed": func(t *testing.T, f fixture, g *workerproto.WorkGrant) {
			t.Helper()
			if err := f.desk.Result(context.Background(), "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7",
				Outcome: workerproto.OutcomeFailed, Why: "the clone failed"}); err != nil {
				t.Fatal(err)
			}
		},
		"stalled": func(t *testing.T, f fixture, g *workerproto.WorkGrant) {
			t.Helper()
			if err := f.desk.Result(context.Background(), "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7",
				Outcome: workerproto.OutcomeStalled, Why: "the gate did not pass"}); err != nil {
				t.Fatal(err)
			}
		},
		"publish refused": func(t *testing.T, f fixture, g *workerproto.WorkGrant) {
			t.Helper()
			pushBranch(t, f.remote)
			if err := f.desk.Result(context.Background(), "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7",
				Outcome: workerproto.OutcomeDone, Branch: "afm/dev-7", Head: "0000000000000000000000000000000000000000"}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, online("ann", 1))
			done := f.build("ann")
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
			end(t, f, g)
			if b := wait(t, done); b.err == nil {
				t.Fatalf("Build = %+v; want it to fail", b.pr)
			}
			noLiveLease(t, f)
		})
	}
}

// A machine that refuses the build, as it cannot bring the ticket's stack
// up as the conductor would, ends it with an error the scheduler
// knows, carrying the machine's reason, so the conductor builds it; the
// lease is taken back. A failed build is no refusal.
func TestABuildAMachineRefusesEndsAsRefused(t *testing.T) {
	t.Parallel()
	for outcome, refused := range map[string]bool{workerproto.OutcomeRefused: true, workerproto.OutcomeFailed: false} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, online("ann", 1))
			done := f.build("ann")
			g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
			if err := f.desk.Result(context.Background(), "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7",
				Outcome: outcome, Why: "this machine has no pack"}); err != nil {
				t.Fatal(err)
			}
			b := wait(t, done)
			if errors.Is(b.err, scheduler.ErrWorkerRefused) != refused || b.err == nil || !strings.Contains(b.err.Error(), "no pack") {
				t.Errorf("Build err = %v; want it to fail with the reason, refused %v", b.err, refused)
			}
			noLiveLease(t, f)
		})
	}
}

// A machine that holds the ticket for a person, as commits
// already pushed are out of the repo's shape, ends the build with an error
// the scheduler holds the ticket on, carrying the machine's reason; it is
// no refusal, so the conductor does not build it, and the lease ends.
func TestABuildAMachineHoldsEndsAsHeldForAPerson(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if err := f.desk.Result(context.Background(), "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7",
		Outcome: workerproto.OutcomeHeld, Why: "commits already pushed are out of shape"}); err != nil {
		t.Fatal(err)
	}
	b := wait(t, done)
	if !errors.Is(b.err, scheduler.ErrHeldForPerson) || errors.Is(b.err, scheduler.ErrWorkerRefused) || !strings.Contains(b.err.Error(), "out of shape") {
		t.Errorf("Build err = %v; want held for a person, with the reason", b.err)
	}
	noLiveLease(t, f)
}

// A machine's lease taken back in the store, as pausing or removing it
// does, ends the build waiting on it, and a grant still queued for it is
// dropped; so does the machine going offline.
func TestATakeBackOutsideTheDeskEndsTheBuild(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, take := range map[string]func(t *testing.T, f fixture, lease string){
		"revoked in the store": func(t *testing.T, f fixture, lease string) {
			t.Helper()
			if err := f.st.RevokeMachineLease(ctx, lease, "machine ann was removed"); err != nil {
				t.Fatal(err)
			}
		},
		"offline": func(t *testing.T, f fixture, _ string) {
			t.Helper()
			m, err := f.st.MachineByName(ctx, "ann")
			if err != nil {
				t.Fatal(err)
			}
			m.State = store.MachineOffline
			if err := f.st.UpdateMachine(ctx, m); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			takeBackEndsBuild(t, take)
		})
	}
}

// takeBackEndsBuild starts a build on ann, takes its queued grant back
// with take, and checks the build ended and the grant was dropped.
func takeBackEndsBuild(t *testing.T, take func(t *testing.T, f fixture, lease string)) {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t, online("ann", 1))
	done := f.build("ann")
	// The grant is queued, not yet asked for.
	var lease string
	waitUntil(t, func() bool {
		l, err := f.st.LiveMachineLease(ctx, "DEV-7")
		lease = l.ID
		return err == nil
	})
	take(t, f, lease)
	b := wait(t, done)
	if !errors.Is(b.err, ErrLeaseRevoked) {
		t.Errorf("Build err = %v; want the lease taken back", b.err)
	}
	if g, err := f.desk.Work(ctx, "ann", &workerproto.WorkRequest{Machine: "ann", Slots: 1}); g != nil || err != nil {
		t.Errorf("Work = %+v, %v; want the queued grant dropped", g, err)
	}
	if _, ok := f.desk.Holds(ctx, "DEV-7"); ok {
		t.Error("the machine still holds DEV-7")
	}
}
