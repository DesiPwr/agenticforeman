package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The Decisions page lists every kind of architect decision in a run,
// newest first, each with its kind, request, decision, reason and tickets.
func TestBackendDecisionsListsEveryKindNewestFirst(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	recorded := []store.Decision{
		{Kind: store.DecisionLease, Question: "Grant or refuse DEV-3's claim on api (request 1)?", Answer: "granted", Reason: "free", Tickets: []string{"DEV-3"}},
		{Kind: store.DecisionLease, Question: "Grant or refuse DEV-4's claim on api (request 2)?", Answer: "refused", Reason: "DEV-3 holds it", Tickets: []string{"DEV-4"}},
		{Kind: store.DecisionContract, Question: "Freeze or refuse the api contract v1?", Answer: "frozen v1", Reason: "fits", Tickets: []string{"DEV-3", "DEV-4"}},
		{Kind: store.DecisionContract, Question: "Freeze or refuse the api contract v2?", Answer: "refused", Reason: "breaks DEV-4", Tickets: []string{"DEV-3"}},
		{Kind: store.DecisionChange, Question: "Accept or refuse DEV-4's request 1 to change the api contract v1?", Answer: "accepted v2", Reason: "needed", Tickets: []string{"DEV-4", "DEV-3"}},
		{Kind: store.DecisionStall, Question: "DEV-5 stalled. Retry it with a new builder, split it, or hold it for a person?", Answer: "retry", Reason: "flaky CI", Tickets: []string{"DEV-5"}},
	}
	for _, d := range recorded {
		d.RunID = f.run.ID
		if _, err := f.st.RecordDecision(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.b.Decisions(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(recorded) {
		t.Fatalf("%d decisions, want %d", len(got), len(recorded))
	}
	for i, d := range got {
		want := recorded[len(recorded)-1-i]
		if d.Kind != want.Kind || d.Question != want.Question || d.Answer != want.Answer || d.Reason != want.Reason ||
			!slices.Equal(d.Tickets, want.Tickets) || d.ID == 0 || d.At.IsZero() {
			t.Errorf("decision %d = %+v, want %+v", i, d, want)
		}
	}
	if _, err := f.b.Decisions(ctx, 99); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("Decisions(99) err = %v, want not found", err)
	}
}
