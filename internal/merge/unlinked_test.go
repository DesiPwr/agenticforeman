package merge

import (
	"context"
	"errors"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A split: DEV-2 was split off DEV-1, which waits for
// it, and DEV-2's plan entry kept a wrong tracker link to DEV-1, both pull
// requests open. Once the link is dropped from the plan, DEV-2 merges
// first rather than waiting on DEV-1, which waits on it.
func TestAnUnlinkedBlockerNoLongerHoldsTheMerge(t *testing.T) {
	t.Parallel()
	h, tk, _ := world()
	h.pulls[1] = github.Pull{Number: 1, State: github.Open, HeadSHA: "c1", URL: "u1", BaseRef: "main"}
	tk["DEV-1"] = store.Ticket{Key: "DEV-1", State: "review", PR: 1}
	p := plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", DependsOn: []string{"DEV-2"}},
		{Key: "DEV-2", DependsOn: []string{"DEV-1"}},
	}, nil)
	if _, err := New(h, tk, PlanProducers(p), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); !errors.Is(err, ErrRefused) {
		t.Fatalf("merging DEV-2 with its stale blocker: err = %v, want refused", err)
	}
	unlinked, ok := p.WithoutBlocker("DEV-2", "DEV-1")
	if !ok {
		t.Fatal("WithoutBlocker refused DEV-2's link to DEV-1")
	}
	if got := PlanProducers(unlinked)("DEV-2"); len(got) != 0 {
		t.Errorf("producers of DEV-2 = %+v, want none once its link to DEV-1 is gone", got)
	}
	if _, err := New(h, tk, PlanProducers(unlinked), nil).Merge(context.Background(), 7, "DEV-2", github.MethodSquash); err != nil {
		t.Errorf("Merge DEV-2 after its link to DEV-1 is gone: %v", err)
	}
	if got := PlanProducers(unlinked)("DEV-1"); len(got) != 1 || got[0].Key != "DEV-2" {
		t.Errorf("producers of DEV-1 = %+v, want DEV-2, which it still waits for", got)
	}
}
