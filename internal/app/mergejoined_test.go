package app

import (
	"context"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// statementJoined is the plan where DEV-28 joined the run writing the
// statement-module contract while DEV-31's pull request, which used it,
// was open.
func statementJoined(k string) plan.Ticket {
	switch k {
	case "DEV-28":
		return plan.Ticket{Key: k, Produces: []string{"statement-module"}, JoinedAfter: []string{"DEV-31", "DEV-32"}}
	case "DEV-31":
		return plan.Ticket{Key: k, Consumes: []string{"statement-module"}}
	}
	return plan.Ticket{Key: k}
}

// Two finished pull requests must not wait on a ticket that had only just
// joined and started building. A ticket joining while another's pull
// request is open and green, both on one contract, leaves the open one at
// the front of the line, whether the joiner is building, open and red on
// a file they share, or open and green, where it waits on the open one.
func TestAJoiningTicketNeverHoldsBackAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		joiner store.Ticket
		setup  func(*fakePRs)
		waits  map[string]string
	}{
		{name: "the joiner is building", joiner: store.Ticket{State: scheduler.StateBuilding},
			waits: map[string]string{"DEV-32": "ci: waits its turn to merge (1 ahead)"}},
		{name: "the joiner's CI failed on a file they share", joiner: store.Ticket{State: scheduler.StateReview, PR: 8},
			setup: func(p *fakePRs) {
				p.files[8] = []string{"f10.go"}
				p.checks["sha8"] = github.Checks{Total: 1, Failing: []string{"test"}}
			}},
		{name: "the joiner is open and green", joiner: store.Ticket{State: scheduler.StateReview, PR: 8},
			setup: func(p *fakePRs) { p.files[8] = []string{"f10.go"} },
			waits: map[string]string{"DEV-28": "ci: waits on DEV-31 (#10 open on GitHub), which had its pull request open when it joined the run, " +
				"and uses the statement-module contract it writes: it merges after it"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := planLineFixture(t, pack.MergeInOrder, statementJoined, nil, nil)
			tt.joiner.Key, tt.joiner.Branch = "DEV-28", "afm/dev-28"
			setTicket(t, h, tt.joiner)
			if tt.setup != nil {
				h.prs.set(func(p *fakePRs) {
					if p.checks == nil {
						p.checks = map[string]github.Checks{}
					}
					tt.setup(p)
				})
			}
			h.poll(t)
			wantLine(t, h.backendFixture, []int{10}, tt.waits)
			m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
			if err != nil {
				t.Fatal(err)
			}
			if got := lineOf(m); !slices.Contains(got, "DEV-31: next in line") {
				t.Errorf("merge line = %q, want DEV-31, open before DEV-28 joined, next", got)
			}
		})
	}
}
