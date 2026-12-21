package scheduler

import (
	"context"
	"sync"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// fakeRepairs holds every ticket but the fix behind it until cleared.
type fakeRepairs struct {
	mu  sync.Mutex
	fix string
	why string
}

func (f *fakeRepairs) FixFirst(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key == f.fix {
		return "", nil
	}
	return f.why, nil
}

func (f *fakeRepairs) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.why = ""
}

// While a red base's fix ticket goes first, the run's other tickets wait,
// saying why, and start once it no longer does.
func TestATicketWaitsWhileARedBasesFixBuildsFirst(t *testing.T) {
	t.Parallel()
	r := newRig(t, "DEV-138")
	why := "waits for the fix BILL-1: main of o/r is red since DEV-28 #8 as mh8, and its fix builds first"
	rep := &fakeRepairs{fix: "BILL-1", why: why}
	s := r.scheduler(t, 1)
	s.d.Repairs = rep
	done := runAsync(context.Background(), s)

	waitForTicket(t, r, "DEV-138", StateQueued, why)
	passes(t, r, 10)
	if n := len(r.builder.startedCh); n != 0 {
		t.Fatalf("%d builders started while the fix goes first", n)
	}
	rep.clear()
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tk := r.ticket(t, "DEV-138"); tk.State != StateDone {
		t.Errorf("DEV-138 = %q, want done once the fix no longer goes first", tk.State)
	}
}

// A decision afm itself applies, such as how to repair a red base, is
// never put to the run's architect to apply.
func TestARunLeavesTheDecisionsAfmAppliesToAfm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-138")
	d, err := decision.File(ctx, r.store, store.PersonDecision{RunID: r.runID, Asker: decision.AskerAfm,
		Question: "main of o/r is red after afm merged DEV-138 #8 as mh8", Tickets: []string{"DEV-138"},
		Options: []string{"Create the fix ticket", "Leave it to a person"}, Recommended: 1, Reason: "the merge broke it"})
	if err != nil {
		t.Fatal(err)
	}
	answer(t, r, d.ID)
	arch := &fakeArchitect{}
	s := r.brokered(t, 1, arch)
	s.d.Decisions = r.store
	if err := finish(t, runAsync(ctx, s)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := arch.seenApplies(); len(got) != 0 {
		t.Errorf("the architect was asked to apply %d decisions, want none of afm's own", len(got))
	}
}
