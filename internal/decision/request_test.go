package decision

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const orbit = "A chargeback shows on every statement it covers"

// A builder's ticket request becomes a decision for a person at once: its
// text, the tickets it touches, and the options to apply, reject or ask in
// the tracker, recommending apply when QA or the architect proposed it.
func TestFileRequestPutsTheRequestToAPerson(t *testing.T) {
	tests := []struct {
		name     string
		req      Request
		tickets  []string
		hold     []string
		recommen int
		want     []string
	}{
		{name: "move proposed by QA", req: Request{Ticket: "XY-4073", Summary: "Move the chargeback criterion",
			Criterion: orbit, MoveTo: []string{"XY-4080", "XY-4081"}, ProposedBy: "qa"},
			tickets: []string{"XY-4073", "XY-4080", "XY-4081"}, hold: []string{"XY-4073"}, recommen: RequestApply,
			want: []string{orbit, "XY-4080, XY-4081", "QA proposed it"}},
		{name: "split proposed by the builder", req: Request{Ticket: "DEV-1", Summary: "Export as CSV", Criterion: "It exports CSV"},
			tickets: []string{"DEV-1"}, hold: []string{"DEV-1"}, recommen: RequestAsk,
			want: []string{"It exports CSV", "a new ticket"}},
		{name: "new ticket", req: Request{Ticket: "DEV-1", Summary: "Add refunds API", Blocks: []string{"DEV-1", "DEV-2"}, Criteria: []string{"A refund posts"}},
			tickets: []string{"DEV-1", "DEV-2"}, recommen: RequestAsk, want: []string{"Add refunds API", "Its criteria: A refund posts."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, run := openStore(t)
			ctx := context.Background()
			d, err := FileRequest(ctx, st, run.ID, tt.req)
			if err != nil {
				t.Fatal(err)
			}
			if d.Asker != AskerTicketRequest || !slices.Equal(d.Tickets, tt.tickets) || !slices.Equal(d.Hold, tt.hold) ||
				d.Recommended != tt.recommen || len(d.Options) != 3 {
				t.Fatalf("decision = %+v", d)
			}
			assertRequestText(t, d, tt.want)
			assertOnlyOpen(t, st, d.ID)
			got, err := RequestOf(ctx, st, d.ID)
			if err != nil || got.Decision != d.ID || got.Criterion != tt.req.Criterion || !slices.Equal(got.MoveTo, tt.req.MoveTo) {
				t.Errorf("RequestOf = %+v, %v", got, err)
			}
		})
	}
}

// A request for a new ticket
// that stated no criteria was offered and filed a ticket afm's join held.
// One is refused with that reason before it is offered; criteria in its
// description, in criteria or split off count.
func TestARequestForANewTicketNeedsCriteria(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		want []string
	}{
		{name: "none", req: Request{Ticket: "DEV-1", Summary: "Add refunds API", Description: "Refunds are missing."}},
		{name: "listed", req: Request{Ticket: "DEV-1", Summary: "S", Criteria: []string{"One", " One ", "Two"}}, want: []string{"One", "Two"}},
		{name: "in the description", req: Request{Ticket: "DEV-1", Summary: "S", Description: "Why.\n\n## Acceptance criteria\n\n* One", Criteria: []string{"Two"}},
			want: []string{"One", "Two"}},
		{name: "split off", req: Request{Ticket: "DEV-1", Summary: "S", Criterion: "One"}, want: []string{"One"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.AllCriteria(); !slices.Equal(got, tt.want) {
				t.Errorf("AllCriteria() = %q, want %q", got, tt.want)
			}
			st, run := openStore(t)
			_, err := FileRequest(context.Background(), st, run.ID, tt.req)
			if refused := errors.Is(err, ErrNoCriteria); refused != (tt.want == nil) {
				t.Fatalf("FileRequest err = %v, want refused %v", err, tt.want == nil)
			}
			if tt.want == nil {
				assertNoneOpen(t, st)
			}
		})
	}
}

func assertNoneOpen(t *testing.T, st *store.Store) {
	t.Helper()
	open, err := st.OpenPersonDecisions(context.Background())
	if err != nil || len(open) != 0 {
		t.Errorf("open decisions = %+v, %v; want none offered", open, err)
	}
}

// assertRequestText checks d's question or reason names each of want, and
// its options are apply, reject and ask, in that order.
func assertRequestText(t *testing.T, d store.PersonDecision, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(d.Question+" "+d.Reason, w) {
			t.Errorf("question %q, reason %q: want %q", d.Question, d.Reason, w)
		}
	}
	for i, w := range []string{"Apply it in the tracker", "Reject it", "Ask in the tracker"} {
		if !strings.HasPrefix(d.Options[i], w) {
			t.Errorf("option %d = %q, want %q", i+1, d.Options[i], w)
		}
	}
}

func assertOnlyOpen(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	if open := openOf(t, st); len(open) != 1 || open[0].ID != id {
		t.Errorf("open = %+v, want decision %d alone", open, id)
	}
}

// a split says which way it runs relative to its source, from a
// fixed set; any other word is refused before it is offered.
func TestARequestsOrderIsOneAfmKnows(t *testing.T) {
	for _, order := range []string{"", OrderBefore, OrderAfter, OrderNeither} {
		if err := CheckRequest(Request{Ticket: "XY-1", Summary: "x", Criterion: orbit, Order: order}); err != nil {
			t.Errorf("order %q: %v, want it taken", order, err)
		}
	}
	if err := CheckRequest(Request{Ticket: "XY-1", Summary: "x", Criterion: orbit, Order: "later"}); err == nil || !strings.Contains(err.Error(), "later") {
		t.Errorf("order later: %v, want it refused by name", err)
	}
}

func TestFileRequestRefusesAMoveWithNoTicket(t *testing.T) {
	st, run := openStore(t)
	if _, err := FileRequest(context.Background(), st, run.ID, Request{Summary: "x", Criterion: orbit}); err == nil {
		t.Fatal("FileRequest = nil error, want the ticket it moves from required")
	}
}

func TestRequestOfAnotherDecisionIsAnError(t *testing.T) {
	st, run := openStore(t)
	d, err := File(context.Background(), st, run44(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RequestOf(context.Background(), st, d.ID); err == nil {
		t.Fatal("RequestOf = nil error for a decision no ticket request filed")
	}
}

// fileTitledRequest files req with a one-line question: a criterion moved
// word for word makes too long a title, so the operator asking writes one.
func fileTitledRequest(t *testing.T, st *store.Store, runID int64, req Request) {
	t.Helper()
	ctx := context.Background()
	d, err := FileRequest(ctx, st, runID, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPersonDecisionTitle(ctx, d.ID, "Apply DEV-1's ticket request?"); err != nil {
		t.Fatal(err)
	}
}

// A ticket request's question ticket relates to every ticket it names,
// the requester included, and blocks none: the request never holds up the
// ticket that asked.
func TestARequestsQuestionTicketBlocksNothing(t *testing.T) {
	for name, req := range map[string]Request{
		"new ticket": {Ticket: "DEV-1", Summary: "Add refunds API", Blocks: []string{"DEV-1", "DEV-2"}, Criteria: []string{"A refund posts"}},
		"move":       {Ticket: "DEV-1", Summary: "Move it", Criterion: orbit, MoveTo: []string{"DEV-3"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, run := openStore(t)
			fileTitledRequest(t, st, run.ID, req)
			tr := &fakeTracker{}
			if err := FileInTracker(ctx, st, tr, tracker.Query{Team: "DEV"}, openOf(t, st), BecauseAsked); err != nil {
				t.Fatal(err)
			}
			if len(tr.filed) != 1 || tr.filed[0].Blocks != "DEV-1" || tr.filed[0].Link != tracker.LinkRelates {
				t.Fatalf("filed %+v, want one question related to DEV-1", tr.filed)
			}
			if len(tr.links) == 0 || slices.ContainsFunc(tr.links, func(l string) bool { return !strings.Contains(l, " related ") }) {
				t.Errorf("links %q, want the other tickets each related", tr.links)
			}
		})
	}
}
