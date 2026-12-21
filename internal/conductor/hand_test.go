package conductor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

type handOutcome struct {
	res workerproto.Result
	err error
}

// handed runs Hand of DEV-7 to ann in the background and gives its
// outcome.
func (f fixture) handed(ctx context.Context) <-chan handOutcome {
	out := make(chan handOutcome, 1)
	go func() {
		res, err := f.desk.Hand(ctx, "ann", workerproto.WorkGrant{Run: f.run.ID,
			Ticket: workerproto.Ticket{Key: "DEV-7", Title: "Show the widgets"},
			Plan:   workerproto.PlanPart{Repo: "acme/web", Base: "main", Branch: "afm/dev-7"}})
		out <- handOutcome{res, err}
	}()
	return out
}

func waitHand(t *testing.T, out <-chan handOutcome) handOutcome {
	t.Helper()
	select {
	case o := <-out:
		return o
	case <-time.After(10 * time.Second):
		t.Fatal("the hand did not end")
		return handOutcome{}
	}
}

// A ticket handed to a machine, as a run building through Remote hands
// it, waits at the desk the machine asks: it is granted to that
// machine alone, its result is what the hand returns, and the lease ends.
func TestAHandedTicketIsGrantedAtTheDeskAndReturnsItsResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1), online("bob", 1))
	ctx := context.Background()
	out := f.handed(ctx)
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if g.Lease == "" || g.Task != workerproto.TaskBuild || g.Plan.Branch != "afm/dev-7" {
		t.Fatalf("grant = %+v", g)
	}
	if other, _ := f.desk.Work(ctx, "bob", &workerproto.WorkRequest{Machine: "bob", Slots: 1}); other != nil {
		t.Errorf("bob got ann's grant %+v", other)
	}
	if err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone, Head: "abc"}); err != nil {
		t.Fatal(err)
	}
	o := waitHand(t, out)
	if o.err != nil || o.res.Outcome != workerproto.OutcomeDone || o.res.Head != "abc" {
		t.Errorf("hand = %+v %v; want done at abc", o.res, o.err)
	}
	if l, _ := f.st.GetMachineLease(ctx, g.Lease); l.RevokedAt.IsZero() {
		t.Error("the finished lease is still live")
	}
	if !strings.Contains(strings.Join(f.kinds(t), ","), EventGranted) {
		t.Errorf("the ticket's record %v lacks the grant", f.kinds(t))
	}
}

// A lease taken back ends the hand, and a result or event sent for it
// afterwards is refused.
func TestATakenBackHandRefusesItsResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	ctx := context.Background()
	out := f.handed(ctx)
	g := ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1})
	if err := f.desk.Revoke(ctx, g.Lease, "ann is offline"); err != nil {
		t.Fatal(err)
	}
	if o := waitHand(t, out); !errors.Is(o.err, ErrLeaseRevoked) {
		t.Fatalf("hand = %v; want taken back", o.err)
	}
	err := f.desk.Result(ctx, "ann", &workerproto.Result{Lease: g.Lease, Ticket: "DEV-7", Outcome: workerproto.OutcomeDone})
	if !errors.Is(err, ErrLeaseRevoked) {
		t.Errorf("a result for a lease taken back = %v; want refused", err)
	}
	err = f.desk.Event(ctx, "ann", &workerproto.EventReport{Lease: g.Lease, Ticket: "DEV-7", Event: EventStarted, Detail: "{}"})
	if !errors.Is(err, ErrLeaseRevoked) {
		t.Errorf("an event for a lease taken back = %v; want refused", err)
	}
}

// A hand to a machine not online is refused at once and leases nothing,
// saying the worker never took it, so the ticket is placed again.
func TestAHandToAMachineNotOnlineIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	for _, state := range []string{store.MachineOffline, store.MachinePaused, store.MachineApproved} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			m := online("ann", 1)
			m.State = state
			f := newFixture(t, m)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			o := waitHand(t, f.handed(ctx))
			if !errors.Is(o.err, ErrLeaseRevoked) || !strings.Contains(o.err.Error(), "the worker never took it") {
				t.Fatalf("hand = %v; want refused, saying the worker never took it", o.err)
			}
			if _, err := f.st.LiveMachineLease(ctx, "DEV-7"); err == nil {
				t.Error("a machine not online was leased the ticket")
			}
		})
	}
}

// A lease taken back in the record by another path, such as the operator
// removing the machine, ends the hand whether or not the worker took the
// grant, and a grant still queued is never handed out.
func TestAHandsLeaseRevokedElsewhereEndsIt(t *testing.T) {
	t.Parallel()
	for name, taken := range map[string]bool{"queued": false, "taken": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, online("ann", 1))
			ctx := context.Background()
			out := f.handed(ctx)
			lease := f.liveLease(t)
			if taken {
				lease = ask(t, f.desk, workerproto.WorkRequest{Machine: "ann", Slots: 1}).Lease
			}
			if err := f.st.RevokeMachineLease(ctx, lease, "machine ann was removed"); err != nil {
				t.Fatal(err)
			}
			if o := waitHand(t, out); !errors.Is(o.err, ErrLeaseRevoked) || !strings.Contains(o.err.Error(), "was removed") {
				t.Fatalf("hand = %v; want taken back, saying why", o.err)
			}
			if g, _ := f.desk.Work(ctx, "ann", &workerproto.WorkRequest{Machine: "ann", Slots: 1}); g != nil {
				t.Errorf("a lease taken back was handed out: %+v", g)
			}
		})
	}
}

// The watch marks a lost machine offline and then takes its leases back;
// a build waiting on one may notice first and take it back itself. The
// watch's take-back of a lease already taken back is then done, not an
// error that stops it, while a lease that never was still is.
func TestTakingBackALeaseAlreadyTakenBackIsDone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	ctx := context.Background()
	_ = f.handed(ctx)
	lease := f.liveLease(t)
	if err := f.st.RevokeMachineLease(ctx, lease, "ann is offline"); err != nil {
		t.Fatal(err)
	}
	if err := f.desk.Revoke(ctx, lease, "ann is offline: no check-in"); err != nil {
		t.Errorf("taking back a lease already taken back = %v; want done", err)
	}
	if err := f.desk.Revoke(ctx, "no-such-lease", "why"); err == nil {
		t.Error("taking back a lease that never was succeeded")
	}
}

// liveLease waits for DEV-7's lease to be granted and queued at the desk.
func (f fixture) liveLease(t *testing.T) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if l, err := f.st.LiveMachineLease(context.Background(), "DEV-7"); err == nil && f.desk.Knows(l.ID) {
			return l.ID
		}
	}
	t.Fatal("DEV-7 was never granted")
	return ""
}

// At the one desk: a work request sent again with the
// id of one answered with a grant gets that grant again until the worker
// starts it; another id does not get it.
func TestARepeatedWorkRequestGetsTheGrantItWasGivenUntilItStarts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, online("ann", 1))
	ctx := context.Background()
	_ = f.handed(ctx)
	lease := f.liveLease(t)
	work := func(id string) *workerproto.WorkGrant {
		t.Helper()
		g, err := f.desk.Work(ctx, "ann", &workerproto.WorkRequest{Machine: "ann", Slots: 1, Request: id})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if g := work("r1"); g == nil || g.Lease != lease {
		t.Fatalf("first ask = %+v; want lease %s", g, lease)
	}
	if g := work("r1"); g == nil || g.Lease != lease {
		t.Fatalf("repeated ask = %+v; want lease %s again", g, lease)
	}
	if g := work("r2"); g != nil {
		t.Fatalf("another request got %+v; want nothing", g)
	}
	f.desk.Acknowledge(lease)
	if g := work("r1"); g != nil {
		t.Fatalf("a repeat after the build started got %+v; want nothing", g)
	}
}
