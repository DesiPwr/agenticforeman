package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A follow-up request the operator rejects because a ticket
// for it exists already, naming its key in the note, sends that key to
// the builder, so it cites the ticket rather than the decision number.
func TestARequestRejectedForAnExistingTicketTellsTheBuilderItsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	if _, err := decision.Answer(ctx, r.store, d.ID, "2", "Already filed as DEV-7.", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ms, err := r.store.Inbox(ctx, r.runID, hub.BuilderName("DEV-1"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ms, func(m store.Message) bool {
		return strings.Contains(m.Body, "cite DEV-7") && strings.Contains(m.Body, fmt.Sprintf("decision %d", d.ID))
	}) {
		t.Errorf("messages to DEV-1's builder = %+v, want one telling it to cite DEV-7 for decision %d", ms, d.ID)
	}
}

// A rejected request with no key in its note sends the builder nothing.
func TestARequestRejectedWithoutAKeySendsTheBuilderNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, _, start := requestRig(t, "In Review")
	d := fileExportRequest(t, r)
	if _, err := decision.Answer(ctx, r.store, d.ID, "2", "not needed", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, runAsync(ctx, start())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ms, _ := r.store.Inbox(ctx, r.runID, hub.BuilderName("DEV-1")); len(ms) != 0 {
		t.Errorf("messages to DEV-1's builder = %+v, want none", ms)
	}
}

// A held ticket whose request is rejected for an existing ticket resumes
// told to cite that ticket's key.
func TestAHeldRequestRejectedForAnExistingTicketResumesCitingItsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, s, filed := chargebackRig(t)
	done := runAsync(ctx, s)
	id := <-filed
	if _, err := decision.Answer(ctx, r.store, id, "2", "XY-4080 covers it already", "Naresh", decision.ViaAfm); err != nil {
		t.Fatal(err)
	}
	if err := finish(t, done); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertOnePrompt(t, r.resumes(), "cite XY-4080")
}
