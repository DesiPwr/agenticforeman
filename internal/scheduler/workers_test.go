package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// fakeWorkers are worker machines with slots, each build held until
// release closes, publishing its pull request through the rig's shipper
// as a worker's builder would.
type fakeWorkers struct {
	slots    map[string]int
	slotsErr error
	shipper  *fakeShipper
	release  chan struct{}
	started  chan string

	mu       sync.Mutex
	running  map[string]int // by machine
	maxSeen  map[string]int // by machine
	builtOn  map[string]string
	buildErr error
	// builds counts each ticket's builds; onBuild, when set, is called
	// under the lock as each starts.
	builds  map[string]int
	onBuild func(f *fakeWorkers, key string)
}

func newWorkers(sh *fakeShipper, slots map[string]int) *fakeWorkers {
	return &fakeWorkers{slots: slots, shipper: sh, release: make(chan struct{}), started: make(chan string, 100),
		running: map[string]int{}, maxSeen: map[string]int{}, builtOn: map[string]string{}}
}

func (f *fakeWorkers) Slots(context.Context) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.slots), f.slotsErr
}

// setSlots changes the workers' slots, as one coming online would.
func (f *fakeWorkers) setSlots(slots map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slots = slots
}

func (f *fakeWorkers) Build(ctx context.Context, machine string, t tracker.Ticket) (github.PR, error) {
	f.mu.Lock()
	f.running[machine]++
	f.maxSeen[machine] = max(f.maxSeen[machine], f.running[machine])
	f.builtOn[t.Key] = machine
	if f.builds == nil {
		f.builds = map[string]int{}
	}
	f.builds[t.Key]++
	if f.onBuild != nil {
		f.onBuild(f, t.Key)
	}
	err := f.buildErr
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.running[machine]--
		f.mu.Unlock()
	}()
	f.started <- t.Key
	select {
	case <-f.release:
	case <-ctx.Done():
		return github.PR{}, fmt.Errorf("fake worker: %w", ctx.Err())
	}
	if err != nil {
		return github.PR{}, err
	}
	pr, err := f.shipper.Publish(ctx, ship.Ticket{Key: t.Key, Title: t.Title}, ship.Work{})
	if err != nil {
		return github.PR{}, fmt.Errorf("fake worker: %w", err)
	}
	return pr, nil
}

// buildsOf is how many builds key had.
func (f *fakeWorkers) buildsOf(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builds[key]
}

func (f *fakeWorkers) on(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builtOn[key]
}

// workerStarted waits for a worker build to start.
func workerStarted(t *testing.T, w *fakeWorkers) string {
	t.Helper()
	return receive(t, w.started, "no worker build started")
}

func receive(t *testing.T, ch chan string, what string) string {
	t.Helper()
	select {
	case key := <-ch:
		return key
	case <-time.After(waitLimit):
		t.Fatal(what)
		return ""
	}
}

func decodePlaced(t *testing.T, body string) Placed {
	t.Helper()
	var p Placed
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func keysNAR(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("DEV-%d", i+1)
	}
	return keys
}

// workerRig is a rig whose placement scores the conductor and workers of
// the given slots, all roomy, so the warm conductor wins while it has a
// free builder and a worker once it has none.
func workerRig(t *testing.T, tickets int, slots map[string]int) (*rig, *fakeWorkers) {
	t.Helper()
	r := newRig(t, keysNAR(tickets)...)
	r.builder.hold = true
	w := newWorkers(r.shipper, slots)
	cands := []Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true, CPUIdle: -1}}
	for _, m := range slices.Sorted(maps.Keys(slots)) {
		c := roomy(m)
		c.FreeSlots = 99
		cands = append(cands, c)
	}
	r.placement = Scored{Machines: fakeMachines{need: Need{Repo: "acme/web"}, cands: cands}}
	r.workers = w
	return r, w
}

// Limits count per machine: with Workers given, the conductor's
// 6 builders and workers of 2 and 3 slots build 11 at once and the twelfth
// waits. A run a server starts gets the server's desk as its Workers
func TestWorkersAddTheirSlotsToHowManyBuildAtOnce(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 12, map[string]int{"ann-mbp": 2, "bo-mini": 3})
	done := runAsync(context.Background(), r.scheduler(t, 6))
	for range 6 {
		started(t, r)
	}
	for range 5 {
		workerStarted(t, w)
	}
	passes(t, r, 3)
	if n := len(r.builder.startedCh) + len(w.started); n != 0 {
		t.Fatalf("%d more builds started with 11 busy; want the twelfth to wait", n)
	}
	close(r.builder.release)
	close(w.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.builder.maxSeen != 6 {
		t.Errorf("conductor builders at once = %d; want 6", r.builder.maxSeen)
	}
	if got := map[string]int{"ann-mbp": w.maxSeen["ann-mbp"], "bo-mini": w.maxSeen["bo-mini"]}; got["ann-mbp"] != 2 || got["bo-mini"] != 3 {
		t.Errorf("worker builds at once = %v; want each worker's slots, 2 and 3", got)
	}
	for _, k := range keysNAR(12) {
		if got := r.ticket(t, k).State; got != StateDone {
			t.Errorf("%s = %q; want done", k, got)
		}
	}
}

// A ticket placed on a worker is recorded as built there, takes no
// conductor builder, and the record names the worker.
func TestATicketPlacedOnAWorkerBuildsThere(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	done := runAsync(context.Background(), r.scheduler(t, 1))
	conductor := started(t, r)
	worker := workerStarted(t, w)
	close(r.builder.release)
	close(w.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 1 {
		t.Errorf("conductor builders = %d; want 1, the other ticket on the worker", len(r.builder.starts))
	}
	if w.on(worker) != "ann-mbp" || conductor == worker {
		t.Errorf("worker built %s on %q; want the ticket the conductor did not build, on ann-mbp", worker, w.on(worker))
	}
	byKey := map[string]Placed{}
	for _, e := range placedEvents(t, r) {
		byKey[e.Subject] = decodePlaced(t, e.Body)
	}
	if byKey[worker].Machine != "ann-mbp" || byKey[conductor].Machine != Conductor {
		t.Errorf("placed = %+v; want %s on ann-mbp and %s on the conductor", byKey, worker, conductor)
	}
}

// Without Workers, nothing changes: a worker placement builds on the
// conductor, with at most its builders at once, and the record says so.
func TestWithoutWorkersAWorkerPlacementBuildsOnTheConductor(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1")
	r.placement = workerPlacement{}
	if err := r.scheduler(t, 1).Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	evs := placedEvents(t, r)
	if len(evs) != 1 {
		t.Fatalf("placed = %+v; want one", evs)
	}
	p := decodePlaced(t, evs[0].Body)
	if p.Machine != Conductor || !strings.Contains(p.Why, "ann-mbp") || !strings.Contains(p.Why, "cannot build on") {
		t.Errorf("placed = %+v; want the conductor, saying ann-mbp was chosen but cannot be built on", p)
	}
}

// A worker that cannot say its slots adds none: the run builds on the
// conductor alone.
func TestWorkerSlotsThatDoNotReadAddNone(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 2})
	w.slotsErr = errors.New("store closed")
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	passes(t, r, 3)
	if n := len(w.started) + len(r.builder.startedCh); n != 0 {
		t.Fatalf("%d builds started beyond the conductor's one builder", n)
	}
	close(r.builder.release)
	close(w.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("conductor builders = %d; want both tickets on the conductor", len(r.builder.starts))
	}
}

// A worker build that fails ends that ticket's build with its error, and
// frees the worker's slot.
func TestAFailedWorkerBuildEndsWithItsError(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w.buildErr = errors.New("the worker went away")
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	key := workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, key).State; got != StateStalled {
		t.Errorf("%s = %q after its worker build failed; want stalled", key, got)
	}
}

// A worker that holds its ticket for a person, as its pushed
// commits are out of the repo's shape, has it held with why, not stalled:
// a person decides how the branch is fixed.
func TestATicketAWorkerHoldsForAPersonIsHeld(t *testing.T) {
	t.Parallel()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w.buildErr = fmt.Errorf("%w: commits already pushed on afm/dev-2 are out of shape", ErrHeldForPerson)
	done := runAsync(context.Background(), r.scheduler(t, 1))
	started(t, r)
	key := workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := r.ticket(t, key)
	if got.State != StateHeld || !strings.Contains(got.Waits, "out of shape") {
		t.Errorf("%s = %q waiting %q; want held, saying why", key, got.State, got.Waits)
	}
	if n := w.buildsOf(key); n != 1 {
		t.Errorf("%s built %d times; want once, then held", key, n)
	}
}

// A worker that refuses a ticket, as it cannot bring its stack up as the
// conductor would, leaves it to the conductor, which builds it
// rather than stall it, and the record says why. A run that also hands
// tickets to workers through Remote, as one under serve does, builds it
// on the conductor too, never handing it back to the worker that refused.
func TestATicketAWorkerRefusesBuildsOnTheConductor(t *testing.T) {
	t.Parallel()
	for name, withRemote := range map[string]bool{"workers only": false, "workers and remote": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			remote := refusedOnWorker(t, withRemote)
			if remote != nil && len(remote.machines()) != 0 {
				t.Errorf("remote asked to build on %v; want the refused ticket kept on the conductor", remote.machines())
			}
		})
	}
}

// refusedOnWorker runs two tickets, one refused by worker ann-mbp, checks
// the conductor built it, and returns the run's Remote, nil without one.
func refusedOnWorker(t *testing.T, withRemote bool) *fakeRemote {
	t.Helper()
	r, w := workerRig(t, 2, map[string]int{"ann-mbp": 1})
	w.buildErr = fmt.Errorf("%w: ann-mbp has pack p2 and the conductor pack p1", ErrWorkerRefused)
	s := r.scheduler(t, 1)
	var remote *fakeRemote
	if withRemote {
		remote = &fakeRemote{t: t, builds: map[string]workerBuild{}}
		s.d.Remote = remote
	}
	done := runAsync(context.Background(), s)
	started(t, r)
	key := workerStarted(t, w)
	close(w.release)
	close(r.builder.release)
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(r.builder.starts) != 2 {
		t.Errorf("conductor builders = %d; want 2, the refused ticket built there too", len(r.builder.starts))
	}
	if got := r.ticket(t, key).State; got != StateDone {
		t.Errorf("%s = %q after a worker refused it; want done on the conductor", key, got)
	}
	var last Placed
	for _, e := range placedEvents(t, r) {
		if e.Subject == key {
			last = decodePlaced(t, e.Body)
		}
	}
	if last.Machine != Conductor || !strings.Contains(last.Why, "ann-mbp refused it") || !strings.Contains(last.Why, "pack p2") {
		t.Errorf("last placement of %s = %+v; want the conductor, saying ann-mbp refused it and why", key, last)
	}
	return remote
}

// PlaceIn weighs what the run has free: a full conductor is ruled out, and
// a worker's free slots are capped at the run's room on it.
func TestScoredPlaceInWeighsTheRoom(t *testing.T) {
	t.Parallel()
	conductor := roomy(Conductor)
	conductor.Warm = true
	cands := []Candidate{conductor, roomy("ann-mbp"), roomy("bo-mini")}
	s := Scored{Machines: fakeMachines{need: Need{Repo: "acme/web"}, cands: cands}}
	ctx := context.Background()
	for _, tt := range []struct {
		name string
		room Room
		want string
	}{
		{"the conductor while it is free", Room{ConductorFree: 1, WorkerFree: map[string]int{"ann-mbp": 1, "bo-mini": 1}}, Conductor},
		{"a worker once the conductor is full", Room{WorkerFree: map[string]int{"bo-mini": 1}}, "bo-mini"},
		{"figures as reported without workers", Room{}, "ann-mbp"},
	} {
		p, err := s.PlaceIn(ctx, tracker.Ticket{Key: "DEV-1"}, tt.room)
		if err != nil || p.Machine != tt.want {
			t.Errorf("%s: place = %+v, %v; want %s", tt.name, p, err, tt.want)
		}
	}
	if _, err := s.PlaceIn(ctx, tracker.Ticket{Key: "DEV-1"}, Room{WorkerFree: map[string]int{}}); !errors.Is(err, ErrNoMachine) {
		t.Errorf("no room anywhere: err = %v; want ErrNoMachine", err)
	}
}
