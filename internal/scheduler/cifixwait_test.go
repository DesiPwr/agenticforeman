package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A CI fix round waiting for a free builder says so on the ticket, for the
// inbox and status, until it may start.
func TestACIFixRoundWaitingForABuilderSaysWhy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 1)
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateReview, Branch: "afm/dev-1", PR: 5}); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5}
	l.inflight["DEV-2"] = true
	if s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatal("the fix round started with every builder busy")
	}
	if got, want := r.ticket(t, "DEV-1").Waits, "CI fix waits: every builder is busy"; got != want {
		t.Fatalf("DEV-1 waits = %q, want %q", got, want)
	}
	delete(l.inflight, "DEV-2")
	if !s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatal("the fix round still waits with a builder free")
	}
	if got := r.ticket(t, "DEV-1").Waits; got != "" {
		t.Fatalf("DEV-1 waits = %q once the round may start, want none", got)
	}
}

// A CI fix round, or a review fix round, starts while another
// ticket of its conflict set builds and holds the surfaces it produces, and
// takes no lease as it starts.
func TestAFixRoundStartsWhileAnotherTicketHoldsItsSurfaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	p := plan.Derive([]plan.Surface{{Name: "api", Paths: []string{"api/**"}}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Produces: []string{"api"}}}, nil)
	s := r.planned(t, 2, p)
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateReview, PR: 5}); err != nil {
		t.Fatal(err)
	}
	l := newLoop()
	l.waiting["DEV-1"] = waitingPR{pr: 5}
	l.inflight["DEV-2"] = true
	if !s.mayFixCI(ctx, l, "DEV-1") {
		t.Fatalf("the CI fix round waits (%q) while DEV-2 holds api", r.ticket(t, "DEV-1").Waits)
	}
	if !s.mayFix(ctx, l, "DEV-1") {
		t.Fatal("the review fix round waits while DEV-2 holds api")
	}
	if got := r.ticket(t, "DEV-1").Waits; got != "" {
		t.Errorf("DEV-1 waits = %q, want none", got)
	}
	if got := leasesOf(t, r, "DEV-1"); len(got) != 0 {
		t.Errorf("DEV-1 leases = %+v as its fix round starts, want none", got)
	}
}

// fakePushes names the surfaces each ticket's push touches.
type fakePushes struct {
	mu       sync.Mutex
	surfaces map[string][]string // by ticket key
}

func (f *fakePushes) PushSurfaces(_ context.Context, ticket, _, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.surfaces[ticket], nil
}

// UnleasedSurfaces names none: the fix rounds these tests run push only
// inside surfaces their tickets produce.
func (f *fakePushes) UnleasedSurfaces(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}

func leasesOf(t *testing.T, r *rig, key string) []store.Lease {
	t.Helper()
	all, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(l store.Lease) bool { return l.TicketKey != key || l.State != store.LeaseGranted })
}

// fixJob is DEV-1's fix round on pull request 5, its push touching touched.
func fixJob(t *testing.T, touched ...string) (*rig, *job) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	s := r.scheduler(t, 2)
	s.d.Pushes = &fakePushes{surfaces: map[string][]string{"DEV-1": touched}}
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelProduces})
	if _, err := r.store.GrantProducedLeases(ctx, r.runID, "DEV-2"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveTicket(ctx, store.Ticket{RunID: r.runID, Key: "DEV-1", State: StateBuilding, PR: 5}); err != nil {
		t.Fatal(err)
	}
	return r, &job{s: s, t: tracker.Ticket{Key: "DEV-1"}, sb: sandbox.Sandbox{Dir: "/w/dev-1", Branch: "afm/dev-1"}, pr: 5, fixRound: fixCI}
}

// A CI fix round in a run leases, before it pushes, the surface its push
// touches, and gives it back once its pull request waits again.
func TestACIFixRoundLeasesTheSurfaceItsPushTouches(t *testing.T) {
	t.Parallel()
	r, _, s := ciRig(t, failedOn("h1", 7, "api/a_test.go:12: want 1", "api/a_test.go"), passedOn("h2"))
	r.surface(t, "api", map[string]string{"DEV-1": store.RelProduces})
	s.d.Pushes = &fakePushes{surfaces: map[string][]string{"DEV-1": {"api"}}}
	done := runAsync(context.Background(), s)
	waitFor(t, "CI green after the fix", func() bool { st, _ := r.ciState(t); return st == CIPassed })

	waitForTicket(t, r, "DEV-1", StateReview, "")
	all, err := r.store.ListLeases(context.Background(), r.runID)
	if err != nil {
		t.Fatal(err)
	}
	// One for the build, one for the fix's push; both given back.
	if len(all) != 2 || slices.ContainsFunc(all, func(l store.Lease) bool {
		return l.Surface != "api" || l.TicketKey != "DEV-1" || l.State != store.LeaseReleased
	}) {
		t.Errorf("leases = %+v, want DEV-1's build's and its fix's on api, released since", all)
	}
	r.personMerges(t, "DEV-1")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A fix that only edits the pull request's description, or files outside
// every surface, pushes at once while another ticket holds its surfaces.
func TestAFixTouchingNoSurfaceNeverWaitsForALease(t *testing.T) {
	t.Parallel()
	r, j := fixJob(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := j.leasePush(ctx); err != nil {
		t.Fatalf("leasePush = %v, want nil at once", err)
	}
	if got := leasesOf(t, r, "DEV-1"); len(got) != 0 {
		t.Errorf("DEV-1 leases = %+v, want none", got)
	}
}

// A fix whose push touches a surface another ticket holds waits for it,
// saying so on the ticket, and takes it once it is released.
func TestAFixTouchingALeasedSurfaceWaitsForIt(t *testing.T) {
	t.Parallel()
	r, j := fixJob(t, "api")
	const why = "CI fix waits: DEV-2 holds api"
	waits := func() bool { return r.ticket(t, "DEV-1").Waits == why }

	// Stopped while it waits, it says why it stopped. The test stops it
	// once the ticket says it waits, never after a fixed time: on a loaded
	// machine a short deadline can pass before it has even asked.
	stopped, stop := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- j.leasePush(stopped) }()
	waitFor(t, "DEV-1 to say its fix waits for api", waits)
	stop()
	if err := awaitErr(t, first, "leasePush to stop"); !errors.Is(err, context.Canceled) {
		t.Fatalf("leasePush while DEV-2 holds api = %v, want it to wait until stopped", err)
	}

	// Asked again, it waits until DEV-2 releases api, then takes it.
	if err := r.store.SetTicketWaits(context.Background(), r.runID, "DEV-1", ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- j.leasePush(context.Background()) }()
	waitFor(t, "DEV-1 to say its fix waits for api again", waits)
	select {
	case err := <-done:
		t.Fatalf("leasePush returned %v while DEV-2 still holds api", err)
	default:
	}
	if _, err := r.store.ReleaseTicketLeases(context.Background(), r.runID, "DEV-2", "done"); err != nil {
		t.Fatal(err)
	}
	if err := awaitErr(t, done, "leasePush to take api once DEV-2 released it"); err != nil {
		t.Fatalf("leasePush once api is free = %v", err)
	}
	got := leasesOf(t, r, "DEV-1")
	if len(got) != 1 || got[0].Surface != "api" || got[0].Reason != store.FixGrantReason {
		t.Errorf("DEV-1 leases = %+v, want api, for the fix", got)
	}
	if w := r.ticket(t, "DEV-1").Waits; w != "" {
		t.Errorf("DEV-1 waits = %q once it has the lease, want none", w)
	}
}

// awaitErr is the error ch carries, failing the test as what never came
// once waitLimit, a backstop far above any real wait, passes.
func awaitErr(t *testing.T, ch <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(waitLimit):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}
