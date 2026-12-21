package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A person merges a ticket ahead of its merge order with --ahead-of-order:
// afm records who and why, and the blocker it went ahead of merges later
// as normal. Without it the refusal is unchanged and names the flag; the
// flag needs who merges.
func TestAMergeAheadOfOrderIsRecordedAndTheBlockerMergesLater(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	// DEV-31 consumes what DEV-28 produces, so it merges after DEV-28.
	_, err := f.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{Method: "squash", By: "naresh"})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "DEV-28 produces api and has not merged (#8 open on GitHub); merge it first") ||
		!strings.Contains(err.Error(), "afm merge DEV-31 --ahead-of-order") {
		t.Fatalf("consumer first: %v, want the refusal as before, naming the flag", err)
	}
	why := "DEV-28 is held until DEV-31 merges"
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{Method: "squash", AheadOfOrder: why}); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("ahead of order with no one named: %v, want it refused as invalid", err)
	}
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{Method: "squash", By: "naresh", AheadOfOrder: why}); err != nil {
		t.Fatalf("ahead of order: %v", err)
	}
	evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-31", EventMergedAheadOfOrder)
	if err != nil || len(evs) != 1 {
		t.Fatalf("ahead-of-order events = %+v, %v; want one", evs, err)
	}
	for _, want := range []string{"naresh", why, "DEV-28"} {
		if !strings.Contains(evs[0].Body, want) {
			t.Errorf("event body %q lacks %q", evs[0].Body, want)
		}
	}
	if _, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{Method: "squash", By: "naresh"}); err != nil {
		t.Fatalf("the blocker after: %v", err)
	}
	if !slices.Equal(f.prs.merges, []int{10, 8}) {
		t.Errorf("merged %v, want #10 ahead of its blocker #8", f.prs.merges)
	}
}

// A draft in the merge line whose only wait is a ticket it merges after,
// says so, and merges with --ahead-of-order: afm marks it ready first.
func TestADraftWaitingOnlyOnItsOrderMergesAheadOfIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "held until DEV-31 is merged", Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
	})
	pr, err := h.b.MergeCheck(ctx, api.Latest, "DEV-31", "")
	if err != nil {
		t.Fatal(err)
	}
	if pr.Ready || pr.MarksReady || !pr.AheadOfOrder {
		t.Fatalf("MergeCheck = %+v, want only its merge order holding it back", pr)
	}
	if _, err := h.b.Merge(ctx, api.Latest, "DEV-31", api.MergeOptions{By: "naresh", AheadOfOrder: "break the circular wait"}); err != nil {
		t.Fatalf("ahead of order: %v", err)
	}
	if got := readiedOf(h.backendFixture); !slices.Contains(got, 10) {
		t.Errorf("marked ready %v, want #10 marked ready before it merged", got)
	}
	h.prs.mu.Lock()
	defer h.prs.mu.Unlock()
	if !slices.Equal(h.prs.merges, []int{10}) {
		t.Errorf("merged %v, want #10", h.prs.merges)
	}
}
