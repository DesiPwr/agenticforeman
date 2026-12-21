package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func (f *fakeBackend) SetLedger(_ context.Context, e LedgerEntry) error {
	return f.record("ledger %s %s %s %s", e.Clause, e.Ticket, e.State, e.Reason)
}

func (f *fakeBackend) IntakeProposals(_ context.Context, id int64) ([]Proposal, error) {
	if f.empty {
		return []Proposal{}, f.record("proposals %d", id)
	}
	return []Proposal{{ID: 5, Intake: id, Kind: "edit", Ticket: "BILL-12", State: "proposed"}}, f.record("proposals %d", id)
}

func (f *fakeBackend) IntakeDelta(_ context.Context, id int64) (IntakeDelta, error) {
	return IntakeDelta{From: "1.3", Unchanged: 2, Added: []Clause{{ID: "prd@v1.4#6.s1"}}}, f.record("delta %d", id)
}

func (f *fakeBackend) ApproveProposal(_ context.Context, id int64, r ApproveRequest) (Proposal, error) {
	return Proposal{ID: id, Kind: "ticket", Ticket: r.Ticket, State: "approved", DecidedBy: r.By},
		f.record("approve %d ticket=%s by=%s", id, r.Ticket, r.By)
}

func TestLedgerAndProposalRoutes(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		empty                    bool
		wantCall, wantBody       string
	}{
		{name: "carry", method: "POST", path: "/intake/ledger", body: `{"clause":"prd@v1#1.s1","ticket":"B-1","state":"carried"}`,
			wantCall: "ledger prd@v1#1.s1 B-1 carried ", wantBody: `"ticket":"B-1"`},
		{name: "proposals", method: "GET", path: "/intake/3/proposals", wantCall: "proposals 3", wantBody: `"kind":"edit"`},
		{name: "no proposals", method: "GET", path: "/intake/3/proposals", empty: true, wantCall: "proposals 3", wantBody: "[]"},
		{name: "delta", method: "GET", path: "/intake/4/delta", wantCall: "delta 4", wantBody: `"from":"1.3"`},
		{name: "approve", method: "POST", path: "/intake/proposals/5/approve", body: `{"ticket":"B-9","by":"ann"}`,
			wantCall: "approve 5 ticket=B-9 by=ann", wantBody: `"state":"approved"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBackend{empty: tt.empty}
			a := call(t, newTestServer(t, b), tt.method, tt.path, tt.body)
			if a.code != http.StatusOK || !strings.Contains(a.body, tt.wantBody) {
				t.Errorf("%s %s = %d %s, want %s", tt.method, tt.path, a.code, a.body, tt.wantBody)
			}
			if b.lastCall() != tt.wantCall {
				t.Errorf("backend call = %q, want %q", b.lastCall(), tt.wantCall)
			}
		})
	}
}

func TestProposalRoutesRefuseABadID(t *testing.T) {
	for _, path := range []string{"/intake/x/proposals", "/intake/0/proposals", "/intake/x/delta"} {
		if a := call(t, newTestServer(t, &fakeBackend{}), "GET", path, ""); a.code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, a.code)
		}
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/intake/proposals/-1/approve", "{}"); a.code != http.StatusBadRequest {
		t.Errorf("approve -1 = %d, want 400", a.code)
	}
}

func TestLedgerAndProposalClient(t *testing.T) {
	b := &fakeBackend{}
	c := newTestClient(t, b, testToken)
	ctx := context.Background()
	if err := c.SetLedger(ctx, LedgerEntry{Clause: "prd@v1#1.s1", State: "nothing", Reason: "built"}); err != nil || b.lastCall() != "ledger prd@v1#1.s1  nothing built" {
		t.Errorf("SetLedger: %v, call %q", err, b.lastCall())
	}
	ps, err := c.IntakeProposals(ctx, 3)
	if err != nil || len(ps) != 1 || ps[0].Ticket != "BILL-12" || ps[0].Intake != 3 {
		t.Errorf("IntakeProposals = %+v, %v", ps, err)
	}
	if d, err := c.IntakeDelta(ctx, 4); err != nil || d.From != "1.3" || len(d.Added) != 1 || b.lastCall() != "delta 4" {
		t.Errorf("IntakeDelta = %+v, %v, call %q", d, err, b.lastCall())
	}
	p, err := c.ApproveProposal(ctx, 5, ApproveRequest{Ticket: "B-9"})
	if err != nil || p.State != "approved" || p.Ticket != "B-9" {
		t.Errorf("ApproveProposal = %+v, %v", p, err)
	}
}
