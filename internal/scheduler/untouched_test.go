package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakePRFiles lists each ticket's pull request's files, finding the ticket
// by the number the shipper gave its pull request.
type fakePRFiles struct {
	mu      sync.Mutex
	shipper *fakeShipper
	byKey   map[string][]string
	reads   int
}

func (f *fakePRFiles) ChangedFiles(_ context.Context, number int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	for key, files := range f.byKey {
		if n, ok := f.shipper.prOf(key); ok && n == number {
			return files, nil
		}
	}
	return nil, errors.New("no such pull request")
}

// sharedSurfacePlan is a case where both tickets change one surface, so
// the plan holds them apart.
func sharedSurfacePlan() plan.Plan {
	return plan.Derive([]plan.Surface{{Name: "shell.access", Paths: []string{"lib/shell/"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"shell.access"}}, {Key: "DEV-2", Produces: []string{"shell.access"}}}, nil)
}

// A ticket held behind another starts when the other's pull request opens
// without touching the surface they share, not after it merges.
func TestAWaiterStartsWhenTheHoldersPullRequestLeavesTheSurfaceAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.prFiles = &fakePRFiles{shipper: r.shipper, byKey: map[string][]string{"DEV-1": {"lib/other/menu.ts", "docs/menu.md"}}}
	done := runAsync(context.Background(), r.planned(t, 2, sharedSurfacePlan()))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once DEV-1's pull request left shell.access alone", got)
	}
	// DEV-1 is merged only here, by the test: DEV-2 started while it was in
	// review.
	if _, ok := r.shipper.prOf("DEV-1"); !ok {
		t.Fatal("DEV-2 started before DEV-1's pull request opened")
	}
	r.shipper.merge("DEV-1")
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A holder whose pull request changes the shared surface keeps the waiter
// back until it merges, as before.
func TestAWaiterStillWaitsForAHolderThatChangesTheSurface(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.prFiles = &fakePRFiles{shipper: r.shipper, byKey: map[string][]string{"DEV-1": {"lib/shell/access.ts"}}}
	done := runAsync(context.Background(), r.planned(t, 2, sharedSurfacePlan()))
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	waitFor(t, "DEV-1's files read", func() bool {
		r.prFiles.mu.Lock()
		defer r.prFiles.mu.Unlock()
		return r.prFiles.reads > 0
	})
	waitForTicket(t, r, "DEV-2", StateQueued, "waits for DEV-1: they share the surface shell.access (a conflict set)")
	passes(t, r, 5)
	select {
	case key := <-r.builder.startedCh:
		t.Fatalf("%s started while DEV-1's pull request, which changes shell.access, was open", key)
	default:
	}
	r.shipper.merge("DEV-1")
	if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once DEV-1 merged", got)
	}
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A consumer waiting for a producer's merge starts when the producer's pull
// request opens without touching the surface it consumes.
func TestAConsumerStartsWhenTheProducersPullRequestLeavesTheSurfaceAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		files  []string
		starts bool
	}{
		{"left alone", []string{"lib/other/menu.ts"}, true},
		{"changed", []string{"lib/shell/access.ts"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			checkConsumerAtReview(t, c.files, c.starts)
		})
	}
}

// checkConsumerAtReview runs a producer and its consumer, the producer's
// pull request changing files, and checks whether the consumer starts while
// that pull request is open, as starts says, or waits for its merge.
func checkConsumerAtReview(t *testing.T, files []string, starts bool) {
	t.Helper()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	r.prFiles = &fakePRFiles{shipper: r.shipper, byKey: map[string][]string{"DEV-1": files}}
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: "shell.access", Paths: []string{"lib/shell/"}}); err != nil {
		t.Fatal(err)
	}
	for ticket, rel := range map[string]string{"DEV-1": store.RelProduces, "DEV-2": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: ticket, Surface: "shell.access", Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	s := r.brokered(t, 2, &fakeArchitect{})
	s.d.Plan = plan.Derive([]plan.Surface{{Name: "shell.access", Paths: []string{"lib/shell/"}, Design: true}},
		[]plan.Ticket{{Key: "DEV-1", Produces: []string{"shell.access"}}, {Key: "DEV-2", Consumes: []string{"shell.access"}}}, nil)
	done := runAsync(ctx, s)
	if got := started(t, r); got != "DEV-1" {
		t.Fatalf("first build = %s", got)
	}
	if !starts {
		waitForTicket(t, r, "DEV-2", StateQueued, "waiting for DEV-1 to merge")
		passes(t, r, 5)
		select {
		case key := <-r.builder.startedCh:
			t.Fatalf("%s started while DEV-1's pull request, which changes shell.access, was open", key)
		default:
		}
	} else if got := started(t, r); got != "DEV-2" {
		t.Fatalf("second build = %s, want DEV-2 once DEV-1's pull request left shell.access alone", got)
	}
	// DEV-1 is merged only here, by the test.
	r.shipper.merge("DEV-1")
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
