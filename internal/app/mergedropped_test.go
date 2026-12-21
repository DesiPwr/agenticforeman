package app

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// ordersAPI is the plan where DEV-31 uses the orders-api contract DEV-28
// writes.
func ordersAPI(k string) plan.Ticket {
	switch k {
	case "DEV-28":
		return plan.Ticket{Key: k, Produces: []string{"orders-api"}}
	case "DEV-31":
		return plan.Ticket{Key: k, Consumes: []string{"orders-api"}}
	}
	return plan.Ticket{Key: k}
}

// A writer closed as WONT DO and dropped from the run, and its consumer,
// green and approved, still waited on the contract it was to write. A
// dropped writer holds nobody: its consumer is next in line, merges once
// green and approved, and afm logs the release once.
func TestADroppedWritersConsumerMergesOnceGreen(t *testing.T) {
	t.Parallel()
	h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
	var logged lockedBuffer
	h.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateDropped, Waits: scheduler.ClosedWaits("WONT DO")})
	h.poll(t)
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"})
	ctx := context.Background()
	m, err := h.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lineOf(m) {
		if strings.Contains(l, "DEV-28") {
			t.Errorf("merge line has %q, want nothing naming DEV-28, which was dropped", l)
		}
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatalf("afm merge DEV-31: %v", err)
	}
	h.prs.mu.Lock()
	merged := slices.Clone(h.prs.merges)
	h.prs.mu.Unlock()
	if !slices.Equal(merged, []int{10}) {
		t.Errorf("merged %v, want #10", merged)
	}
	if n := strings.Count(logged.String(), "no longer waits on a dropped ticket"); n != 1 {
		t.Errorf("logged the release %d times, want once:\n%s", n, logged.String())
	}
}
