package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// apiSurface adds the surface "api", with links naming each ticket's
// relation to it.
func (r *rig) apiSurface(t *testing.T, links map[string]string) {
	t.Helper()
	ctx := context.Background()
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	for ticket, rel := range links {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: ticket, Surface: "api", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *rig) grant(t *testing.T, surface, ticket string) store.Lease {
	t.Helper()
	ctx := context.Background()
	l, err := r.store.RequestLease(ctx, store.Lease{RunID: r.runID, Surface: surface, TicketKey: ticket})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetLeaseState(ctx, r.runID, l.ID, store.LeaseGranted, ""); err != nil {
		t.Fatal(err)
	}
	return l
}

func (r *rig) leaseState(t *testing.T, id int64) string {
	t.Helper()
	leases, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range leases {
		if l.ID == id {
			return l.State
		}
	}
	t.Fatalf("no lease %d", id)
	return ""
}

func TestConsumerStartsOnlyOnceItsContractIsFrozen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	r.builder.hold = true
	done := runAsync(ctx, r.scheduler(t, 2))

	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s, want the producer", got)
	}
	// DEV-2 is ready in the tracker and a slot is free, but the contract it
	// consumes is not frozen, so it waits, queued, saying for what.
	waitFor(t, "DEV-2 queued for the contract", func() bool {
		tk, err := r.store.GetTicket(ctx, r.runID, "DEV-2")
		return err == nil && tk.State == StateQueued && tk.Waits == "waits for a frozen contract on api"
	})
	if _, err := r.store.ProposeContract(ctx, r.runID, "api", "builder-DEV-1", "v1"); err != nil {
		t.Fatal(err)
	}
	passes(t, r, 10)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started with the contract only proposed", key)
	default:
	}
	if err := r.store.FreezeContract(ctx, r.runID, "api", 1); err != nil {
		t.Fatal(err)
	}
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want the consumer once the contract froze", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want built to done", got)
	}
}

func TestConsumerOfANeverFrozenContractIsNotBuilt(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-2")
	// DEV-1 produces api but is not ready, so nobody freezes the contract.
	r.apiSurface(t, map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes})
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a consumer was built against no frozen contract")
	}
	if got := r.ticket(t, "DEV-2").State; got != StateHeld {
		t.Errorf("DEV-2 = %q, want held", got)
	}
}

type brokenSurfaces struct{}

var errBroken = errors.New("store is down")

func (brokenSurfaces) UnfrozenConsumed(context.Context, int64, string) ([]string, error) {
	return nil, errBroken
}

func (brokenSurfaces) GrantProducedLeasesBeside(context.Context, int64, string, store.Beside) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) GrantProducedLeasesOn(context.Context, int64, string, []string, store.Beside) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) GrantPushLeases(context.Context, int64, string, []string, store.Beside) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) ReleaseTicketLeases(context.Context, int64, string, string) (int, error) {
	return 0, errBroken
}

func (brokenSurfaces) KeepStoppedLeases(context.Context, int64, string) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) ExpireIdleLeases(context.Context, int64, time.Time) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) ListSurfaces(context.Context, int64) ([]store.Surface, error) {
	return nil, errBroken
}

func (brokenSurfaces) ListLeases(context.Context, int64) ([]store.Lease, error) {
	return nil, errBroken
}

func (brokenSurfaces) WaitingLeases(context.Context, int64) ([]store.LeaseWait, error) {
	return nil, errBroken
}

func (brokenSurfaces) GrantWaitingLease(context.Context, int64, int64, string) error {
	return errBroken
}

func (brokenSurfaces) SetLeaseState(context.Context, int64, int64, string, string) error {
	return errBroken
}

func (brokenSurfaces) PendingContracts(context.Context, int64) ([]store.ContractVersion, error) {
	return nil, errBroken
}

func (brokenSurfaces) ProducedWithConsumers(context.Context, int64, string) ([]store.Surface, error) {
	return nil, errBroken
}

func (brokenSurfaces) FrozenFromOtherRepos(context.Context, int64, string) ([]store.ContractVersion, error) {
	return nil, errBroken
}

func (brokenSurfaces) ProducersOf(context.Context, int64, string) ([]string, error) {
	return nil, errBroken
}

func (brokenSurfaces) ConsumersOf(context.Context, int64, string) ([]string, error) {
	return nil, errBroken
}

func (brokenSurfaces) FrozenContract(context.Context, int64, string) (store.ContractVersion, error) {
	return store.ContractVersion{}, errBroken
}

func (brokenSurfaces) PendingContractChanges(context.Context, int64) ([]store.ContractChange, error) {
	return nil, errBroken
}

func (brokenSurfaces) OpenPauses(context.Context, int64, string) ([]store.Pause, error) {
	return nil, errBroken
}

func TestReadinessThatCannotBeCheckedStartsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	s := r.scheduler(t, 1)
	s.d.Surfaces = brokenSurfaces{}
	s.cfg.LeaseIdle = time.Hour
	if err := finish(t, runAsync(context.Background(), s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 0 {
		t.Error("a ticket was built with its readiness unchecked")
	}
}

func TestLeasesEndWhenTheTicketLeavesBuilding(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.apiSurface(t, nil)
	mine := r.grant(t, "api", "DEV-1")
	r.builder.hold = true
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	if got := r.leaseState(t, mine.ID); got != store.LeaseGranted {
		t.Errorf("lease while building = %s, want granted", got)
	}
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.leaseState(t, mine.ID); got != store.LeaseReleased {
		t.Errorf("lease after the build = %s, want released", got)
	}
}

func TestIdleLeasesExpire(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.apiSurface(t, nil)
	idle := r.grant(t, "api", "DEV-9") // a ticket no builder is editing
	// An hour on the scheduler's clock, with no waiting in real time.
	r.leaseIdle = time.Minute
	r.clock = func() time.Time { return time.Now().Add(time.Hour) }
	if err := finish(t, runAsync(context.Background(), r.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.leaseState(t, idle.ID); got != store.LeaseReleased {
		t.Errorf("idle lease = %s, want released", got)
	}

	r2 := newRig(t)
	r2.apiSurface(t, nil)
	kept := r2.grant(t, "api", "DEV-9")
	if err := finish(t, runAsync(context.Background(), r2.scheduler(t, 1))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r2.leaseState(t, kept.ID); got != store.LeaseGranted {
		t.Errorf("lease with no idle limit = %s, want granted", got)
	}
}
