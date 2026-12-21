package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// holdAsPR gives key a granted lease on commands while its pull request is
// open, as a base update's lease does, so the surface is held by a PR.
func (r *rig) holdAsPR(t *testing.T, key string) {
	t.Helper()
	ctx := context.Background()
	l, err := r.store.RequestLease(ctx, store.Lease{RunID: r.runID, TicketKey: key, Surface: commands, Reason: "base update"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SetLeaseState(ctx, r.runID, l.ID, store.LeaseGranted, "base update"); err != nil {
		t.Fatal(err)
	}
}

// TestBuilderBlockedOnALeaseResumesWhenTheHolderMerges: a builder claimed a
// surface another ticket's pull request held and
// reported blocked before the claim was ruled. The claim waits for the
// holder rather than the ticket being held for a person, the status says so,
// and once the holder merges afm grants the claim and resumes the builder.
func TestBuilderBlockedOnALeaseResumesWhenTheHolderMerges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1", "DEV-2")
	r.shipper.autoMerge = false
	s := r.scheduler(t, 1)
	r.gated(t, s)() // the architect answers at once
	r.builder.scripts["DEV-2"] = []turn{{text: blockedReport}}
	r.builder.onStart = func(key string) {
		if key != "DEV-2" {
			return
		}
		r.holdAsPR(t, "DEV-1")
		r.claimAs(t, key) // and reports blocked straight away, unruled
	}
	done := runAsync(ctx, s)
	waitForTicket(t, r, "DEV-2", StateBuilding, "waits for "+commands+", held by DEV-1")
	if got := r.ticket(t, "DEV-2").State; got == StateHeld {
		t.Fatal("DEV-2 is held for a person, want it waiting for the lease")
	}
	if len(r.builder.resumes) != 0 {
		t.Fatalf("resumes = %d before DEV-1 merged, want none", len(r.builder.resumes))
	}
	r.shipper.merge("DEV-1")
	r.mergeOnceOpen(t, "DEV-2")
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want done", got)
	}
	if len(r.builder.resumes) != 1 {
		t.Fatalf("resumes = %d, want DEV-2 resumed once", len(r.builder.resumes))
	}
	res := r.builder.resumes[0]
	if keyOf(res.Dir) != "DEV-2" || res.SessionID != "sess-DEV-2" || !strings.Contains(res.Prompt, "granted") ||
		!strings.Contains(res.Prompt, commands) {
		t.Errorf("resume = %+v, want DEV-2's session told its claim on %s is granted", res, commands)
	}
	if st := r.claimState(t, "DEV-2"); st != store.LeaseReleased {
		t.Errorf("DEV-2's claim = %q, want granted, then released as it left building", st)
	}
}

// A builder that reports blocked before its claim on a free surface is
// ruled is resumed with the grant, and finishes. The architect answers only
// once afm waits on the claim, so the grant cannot land before the report.
func TestBuilderBlockedBeforeItsClaimIsGrantedResumesWithTheGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-2")
	s := r.scheduler(t, 1)
	answer := r.gated(t, s)
	r.builder.scripts["DEV-2"] = []turn{{text: blockedReport}}
	r.builder.onStart = func(key string) { r.claimAs(t, key) }
	done := runAsync(ctx, s)
	waitFor(t, "DEV-2 to wait on its claim", func() bool { return r.awaiting(t, "DEV-2") })
	answer()
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-2").State; got != StateDone {
		t.Errorf("DEV-2 = %q, want done", got)
	}
	if len(r.builder.resumes) != 1 || !strings.Contains(r.builder.resumes[0].Prompt, "granted") {
		t.Errorf("resumes = %+v, want one telling DEV-2 its claim is granted", r.builder.resumes)
	}
}

// A builder blocked for any other reason stays held: here its claim, made
// just before it reported blocked, is refused.
func TestBuilderBlockedOnARefusedClaimStaysHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, "DEV-1")
	if err := r.store.SaveSurface(ctx, store.Surface{RunID: r.runID, Name: commands, Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	r.builder.scripts["DEV-1"] = []turn{{text: blockedReport}}
	r.builder.onStart = func(key string) { r.claimAs(t, key) }
	if err := finish(t, runAsync(ctx, r.brokered(t, 1, &fakeArchitect{refuse: "split the work"}))); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := r.ticket(t, "DEV-1"); got.State != StateHeld || got.Waits != "" {
		t.Errorf("DEV-1 = %q waiting %q, want held for a person", got.State, got.Waits)
	}
	if len(r.builder.resumes) != 0 {
		t.Errorf("resumes = %d, want none", len(r.builder.resumes))
	}
}
