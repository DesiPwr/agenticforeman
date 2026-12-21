package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket that joined the run writing a
// surface the plan's consumer uses is not a producer the consumer's plan
// gave it, so the start check, reading the plan's one rule, lets the
// consumer build beside it rather than wait for its contract. The store
// still links the joiner as a producer, as a join records it.
func TestAJoinedProducerDoesNotHoldAConsumerPlannedBeforeIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "XY-1", "XY-2")
	r.shipper.autoMerge = false
	sf := plan.Surface{Name: "api.operator-feed", Paths: []string{"internal/api/feed/"}, Design: true}
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: sf.Name, Paths: sf.Paths}); err != nil {
		t.Fatal(err)
	}
	for key, rel := range map[string]string{"XY-1": store.RelProduces, "XY-2": store.RelConsumes} {
		if err := r.store.LinkTicketSurface(ctx, store.TicketSurface{RunID: r.runID, TicketKey: key, Surface: sf.Name, Relation: rel}); err != nil {
			t.Fatal(err)
		}
	}
	tickets := []plan.Ticket{{Key: "XY-1", Produces: []string{sf.Name}, Joined: 1}, {Key: "XY-2", Consumes: []string{sf.Name}}}
	s := r.planned(t, 2, plan.Derive([]plan.Surface{sf}, tickets, nil))
	done := runAsync(ctx, s)
	got := []string{started(t, r), started(t, r)}
	slices.Sort(got)
	if !slices.Equal(got, []string{"XY-1", "XY-2"}) {
		t.Fatalf("started %v, want XY-1 and XY-2 at once: XY-1 joined after XY-2 was planned", got)
	}
	for _, k := range got {
		waitFor(t, k+"'s pull request", func() bool {
			_, ok := r.shipper.prOf(k)
			return ok
		})
		r.personMerges(t, k)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
}
