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
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// An operator's release of DEV-31's wait on DEV-28's contract, DEV-28 in a
// fix round, lets DEV-31 be marked ready and merged; the release is kept
// with the plan and listed.
func TestAHandReleaseOfAContractWaitLetsTheWaitingTicketMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateBuilding, Waits: "fix round 2", Branch: "afm/dev-28", PR: 8})
	h.poll(t)
	if got := readiedOf(h.backendFixture); slices.Contains(got, 10) {
		t.Fatalf("marked ready %v before the release, want #10 waiting on DEV-28", got)
	}
	res, err := h.b.ReleaseContractWait(ctx, api.RunRef(h.run.ID), api.ContractReleaseOptions{
		Ticket: "DEV-31", Writer: "DEV-28", Why: "it only adds a client beside the API", By: "ana",
	})
	if err != nil {
		t.Fatalf("ReleaseContractWait: %v", err)
	}
	if !strings.Contains(res.Text, "DEV-31 does not wait on DEV-28's orders-api contract") {
		t.Errorf("result = %q, want the release listed", res.Text)
	}
	evs, err := h.st.ListKindEvents(ctx, h.run.ID, store.EventContractWaitReleased)
	if err != nil || len(evs) != 1 {
		t.Errorf("release events = %+v, %v; want one", evs, err)
	}
	h.poll(t)
	if got := readiedOf(h.backendFixture); !slices.Contains(got, 10) {
		t.Fatalf("marked ready %v after the release, want #10", got)
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
	})
	if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
		t.Fatalf("merge DEV-31 after the release: %v", err)
	}
}

// orbitTests is the plan where DEV-28 writes the orbit-tests surface, and
// DEV-31 adds to it too and uses its contract.
func orbitTests(k string) plan.Ticket {
	switch k {
	case "DEV-28":
		return plan.Ticket{Key: k, Produces: []string{"orbit-tests"}}
	case "DEV-31":
		return plan.Ticket{Key: k, Produces: []string{"orbit-tests"}, Consumes: []string{"orbit-tests"}}
	}
	return plan.Ticket{Key: k}
}

// A ticket that only adds files under a surface whose contract another
// writes, changing no file the other's pull request changes, does not wait
// on the other's contract; one that edits a file the other changes still
// does, and afm merge agrees with the line.
func TestATicketAddingBesideAContractsWriterDoesNotWaitOnIt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files []string
		next  bool
	}{
		{name: "adds its own files", files: []string{"tests/orbit/chargeback_test.go"}, next: true},
		{name: "edits the writer's file", files: []string{"tests/orbit/chargeback_test.go", "tests/orbit/seam.go"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			h := planLineFixture(t, pack.MergeInOrder, orbitTests, map[string]bool{"orbit-tests": true}, nil)
			setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateBuilding, Waits: "fix round 2", Branch: "afm/dev-28", PR: 8})
			h.prs.set(func(p *fakePRs) {
				p.files[8] = []string{"tests/orbit/seam.go"}
				p.files[10] = tt.files
			})
			h.poll(t)
			if got := slices.Contains(readiedOf(h.backendFixture), 10); got != tt.next {
				t.Fatalf("marked ready %v, want #10 readied %v; DEV-31 %q", readiedOf(h.backendFixture), tt.next, reasons(t, h.backendFixture)["DEV-31"])
			}
			if !tt.next {
				return
			}
			h.prs.set(func(p *fakePRs) {
				p.approval = github.Approval{Approvers: []string{"ann"}}
				p.decisions[10] = "APPROVED"
				pr := p.pulls[10]
				pr.Draft, pr.MergeState = false, "clean"
				p.pulls[10] = pr
			})
			if _, err := h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"}); err != nil {
				t.Fatalf("merge DEV-31, which only adds beside DEV-28: %v", err)
			}
		})
	}
}

// A release of a pair whose plan has no contract wait is refused as
// invalid, and the plan is left as it was.
func TestAHandReleaseWithoutAContractWaitIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := planLineFixture(t, pack.MergeInOrder, ordersAPI, map[string]bool{"orders-api": true}, nil)
	_, err := h.b.ReleaseContractWait(ctx, api.RunRef(h.run.ID), api.ContractReleaseOptions{Ticket: "DEV-28", Writer: "DEV-31", Why: "w"})
	if !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	evs, _ := h.st.ListKindEvents(ctx, h.run.ID, store.EventContractWaitReleased)
	if len(evs) != 0 {
		t.Errorf("release events = %+v, want none", evs)
	}
}
