package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/merge"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// joinedBefore272 is the plan as an older afm saved it: DEV-28 joined
// writing the statement-module contract that DEV-31's open pull request
// uses, and nothing recorded that DEV-31's was open, so DEV-31 waits on
// it.
func joinedBefore272(k string) plan.Ticket {
	t := statementJoined(k)
	t.JoinedAfter = nil
	return t
}

// An open and green pull request still waited on a ticket that joined
// hours later, because that ticket joined under an older afm. A run
// restored from such a store shows the open pull request first after one
// poll, the joiner waits on it, and the move is said once, however many
// polls follow.
func TestATicketThatJoinedUnderAnOlderAfmStopsHoldingBackAnOpenPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := planLineFixture(t, pack.MergeInOrder, joinedBefore272, nil, nil)
	if _, err := h.st.AppendEvent(ctx, store.Event{RunID: h.run.ID, Kind: scheduler.EventTicketJoined, Subject: "DEV-28",
		Body: "joined the run: filed under XY-3508 after planning"}); err != nil {
		t.Fatal(err)
	}
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	h.prs.set(func(p *fakePRs) { p.files[8] = []string{"f10.go"} })
	h.poll(t)
	wantLine(t, h.backendFixture, []int{10}, map[string]string{"DEV-28": "ci: waits on DEV-31 (#10 open on GitHub), which had its pull request open " +
		"when it joined the run, and uses the statement-module contract it writes: it merges after it"})
	m, err := h.b.EpicMerges(ctx, fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := lineOf(m); !slices.Contains(got, "DEV-31: next in line") {
		t.Errorf("merge line = %q, want DEV-31, open before DEV-28 joined, next", got)
	}
	h.poll(t)
	evs, err := h.st.ListKindEvents(ctx, h.run.ID, EventLineReordered)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, e := range evs {
		said = append(said, e.Subject+": "+e.Body)
	}
	want := []string{"DEV-28: joined after DEV-31's pull request opened", "DEV-28: joined after DEV-32's pull request opened"}
	if !slices.Equal(said, want) {
		t.Errorf("re-orderings said %q, want %q, once each", said, want)
	}
}

// afm merge reads the plan the same way: the open pull request merges
// without waiting for the ticket that joined before the open pull
// request was recorded, and the joiner is refused until it has.
func TestAfmMergeTakesThePullRequestOpenBeforeAnOldJoiner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: "running", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(plan.Derive(nil, []plan.Ticket{
		{Key: "DEV-1", Produces: []string{"api"}}, {Key: "DEV-2", Consumes: []string{"api"}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-2", State: "review", PR: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: scheduler.EventTicketJoined, Subject: "DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-1", State: "review", PR: 1}); err != nil {
		t.Fatal(err)
	}
	h := openPulls()
	_, err = mergeTicket(ctx, st, h, outsideProducers{}, r, "DEV-1", "squash", "", 0, false, nil)
	if !errors.Is(err, merge.ErrRefused) || !strings.Contains(err.Error(), "DEV-2 (#2 open on GitHub) had its pull request open when DEV-1 joined the run") {
		t.Fatalf("joiner first: err = %v, want a refusal naming DEV-2", err)
	}
	if _, err := mergeTicket(ctx, st, h, outsideProducers{}, r, "DEV-2", "squash", "", 0, false, nil); err != nil {
		t.Fatalf("Merge DEV-2: %v; its pull request was open before DEV-1 joined", err)
	}
	if !slices.Equal(h.merged, []int{2}) {
		t.Errorf("merged %v, want DEV-2's #2", h.merged)
	}
}
