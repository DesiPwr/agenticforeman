package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// feedSurface is the api.operator-feed surface, and feedPlan its plan:
// DEV-28 defines the feed and DEV-31 was said to consume it.
var feedSurface = plan.Surface{Name: "api.operator-feed", Paths: []string{"internal/api/feed/"}, Design: true}

func feedPlan(k string) plan.Ticket {
	switch k {
	case "DEV-28":
		return plan.Ticket{Key: k, Produces: []string{feedSurface.Name}}
	case "DEV-31":
		return plan.Ticket{Key: k, Consumes: []string{feedSurface.Name}}
	}
	return plan.Ticket{Key: k}
}

// feedFixture is the line fixture, merging in any order, with feedPlan
// approved on the feed's surface map, DEV-28 still building with no pull
// request, and DEV-31's #10 approved, green and ready but for its order,
// changing files.
func feedFixture(t *testing.T, files []string) *hookFixture {
	t.Helper()
	ctx := context.Background()
	h := planLineFixture(t, pack.MergeAny, feedPlan, nil, nil)
	var tickets []plan.Ticket
	for _, k := range []string{"DEV-28", "DEV-31", "DEV-32"} {
		tickets = append(tickets, feedPlan(k))
	}
	body, err := json.Marshal(plan.Derive([]plan.Surface{feedSurface}, tickets, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SavePlan(ctx, h.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := h.st.ApprovePlan(ctx, h.run.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateBuilding, Branch: "afm/dev-28"})
	h.b.cfg.Tracker = func() (ticketGetter, error) {
		return &fakeMover{status: map[string]string{"DEV-28": "In Progress"}}, nil
	}
	h.prs.set(func(p *fakePRs) {
		p.approval = github.Approval{Approvers: []string{"ann"}}
		p.decisions[10] = "APPROVED"
		pr := p.pulls[10]
		pr.Draft, pr.MergeState = false, "clean"
		p.pulls[10] = pr
		p.files[10] = files
	})
	return h
}

// The start check let a ticket build, the inbox listed it ready, and afm
// merge refused it. With one rule they agree: a consumer whose pull
// request touched the surface waits, the inbox and Ready to merge say for
// whom, and afm merge refuses it naming the same ticket; one whose pull
// request touched none of the surface's paths is an over-claim, recorded,
// listed ready, and merges with the command the inbox shows.
func TestStartInboxAndMergeReadOneContractWaitRule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   []string
		waits   bool
		claimed bool // recorded as an over-claim
	}{
		{name: "the consumer touched the surface", files: []string{"internal/api/feed/feed.go", "f10.go"}, waits: true},
		{name: "the consumer never touched the surface", files: []string{"web/inbox.go", "f10.go"}, claimed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := feedFixture(t, tt.files)
			wantStartWaits(t, h)
			h.poll(t)
			seen := readAll(t, h)
			if tt.waits {
				wantWaitsForDEV28(t, seen)
			} else {
				wantReady(t, seen)
			}
			wantOverClaims(t, h, tt.claimed)
		})
	}
}

// wantStartWaits fails unless the rule the start check reads (scheduler
// definers, through HoldsContract) has DEV-31 wait on DEV-28's contract.
func wantStartWaits(t *testing.T, h *hookFixture) {
	t.Helper()
	p, err := h.b.approvedPlan(context.Background(), h.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if holds, decided := p.HoldsContract("DEV-31", "DEV-28", feedSurface.Name); !holds || !decided {
		t.Fatalf("HoldsContract(DEV-31, DEV-28) = %v, %v; want the start check to hold DEV-31", holds, decided)
	}
}

// seenAs is DEV-31 as the inbox, the operator feed, Ready to merge and
// afm merge see it.
type seenAs struct {
	inbox   string
	merging string
	check   api.MergePR
	merge   error
}

func readAll(t *testing.T, h *hookFixture) seenAs {
	t.Helper()
	ctx := context.Background()
	s := seenAs{inbox: reasons(t, h.backendFixture)["DEV-31"]}
	feed, err := h.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range feed.Merging {
		if m.Ticket == "DEV-31" {
			s.merging = m.Waits
		}
	}
	if s.check, err = h.b.MergeCheck(ctx, api.RunRef(h.run.ID), "DEV-31", ""); err != nil {
		t.Fatal(err)
	}
	_, s.merge = h.b.MergeEpicPR(ctx, fixtureEpic, "DEV-31", api.EpicMergeRequest{Confirm: true, By: "ann"})
	return s
}

func wantWaitsForDEV28(t *testing.T, s seenAs) {
	t.Helper()
	if !strings.HasPrefix(s.inbox, "ci: waits for DEV-28 to merge first: DEV-28 produces api.operator-feed and has not merged") {
		t.Errorf("inbox = %q, want it waiting for DEV-28, not ready", s.inbox)
	}
	if s.merging != "order" {
		t.Errorf("feed merging = %q, want an order wait", s.merging)
	}
	if s.check.Ready || len(s.check.Waits) == 0 || !strings.Contains(s.check.Waits[0], "waits for DEV-28 to merge first") {
		t.Errorf("Ready to merge = ready %v waits %q, want it waiting for DEV-28", s.check.Ready, s.check.Waits)
	}
	if s.merge == nil || !strings.Contains(s.merge.Error(), "DEV-28") {
		t.Errorf("afm merge = %v, want it refused naming DEV-28", s.merge)
	}
}

func wantReady(t *testing.T, s seenAs) {
	t.Helper()
	if s.inbox != "merge: ready to merge" || s.merging != "ready" {
		t.Errorf("inbox = %q, feed merging = %q; want ready to merge", s.inbox, s.merging)
	}
	if !s.check.Ready {
		t.Errorf("Ready to merge = waits %q, want ready", s.check.Waits)
	}
	if s.merge != nil {
		t.Errorf("afm merge = %v, want it merged as the inbox says", s.merge)
	}
}

// wantOverClaims fails unless DEV-31's over-claim is recorded once when
// claimed, and not at all otherwise.
func wantOverClaims(t *testing.T, h *hookFixture, claimed bool) {
	t.Helper()
	evs, err := h.st.ListSubjectEvents(context.Background(), h.run.ID, "DEV-31", EventOverClaim)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	if claimed {
		want = 1
	}
	if len(evs) != want {
		t.Errorf("over-claims recorded = %d, want %d, however often it is read", len(evs), want)
	}
}
