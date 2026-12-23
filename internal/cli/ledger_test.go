package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// deltaDoc is v1.4 of r's document compared with v1.3: one clause
// reworded, one added, one removed, BILL-12 sent back and BILL-13 not.
func deltaDoc(r api.IntakeRequest) api.IntakeDoc {
	return api.IntakeDoc{ID: 4, Name: r.Name, Epic: r.Epic, Version: "1.4", Clauses: 9, DeltaFrom: "1.3", Delta: &api.IntakeDelta{
		Unchanged: 7,
		Changed: []api.ClauseChange{{Old: api.Clause{ID: "prd@v1.3#4.2.1.s1", Text: "Totals add up."},
			New: api.Clause{ID: "prd@v1.4#4.2.1.s1", Text: "Totals add up, less discounts."}}},
		Added:   []api.Clause{{ID: "prd@v1.4#6.s1", Text: "Invoices are emailed."}},
		Removed: []api.Clause{{ID: "prd@v1.3#5.s1", Label: "Scope", Text: "EU only."}},
		Proposals: []api.Proposal{
			{ID: 8, Kind: "edit", Ticket: "BILL-12", OldClause: "prd@v1.3#4.2.1.s1", NewClause: "prd@v1.4#4.2.1.s1", State: "proposed"},
			{ID: 9, Kind: "ticket", NewClause: "prd@v1.4#6.s1", NewText: "Invoices are emailed.", State: "proposed"},
		},
		Report: []api.ClauseReport{
			{Old: &api.Clause{ID: "prd@v1.3#4.2.1.s1"}, New: &api.Clause{ID: "prd@v1.4#4.2.1.s1"}, Tickets: []string{"BILL-12"},
				Recommendation: api.RecommendNewTicket, Why: "BILL-12 is already started"},
			{Old: &api.Clause{ID: "prd@v1.3#5.s1"}, Recommendation: api.RecommendNoWork, Why: "no ticket carries it"},
		},
	}}
}

func (b *apiBackend) SetLedger(_ context.Context, e api.LedgerEntry) error {
	if e.Remove {
		return b.record("ledger %s %s %s remove", e.Clause, e.Ticket, e.State)
	}
	return b.record("ledger %s %s %s", e.Clause, e.Ticket, e.State)
}

func (b *apiBackend) IntakeProposals(_ context.Context, id int64) ([]api.Proposal, error) {
	if b.empty {
		return nil, b.record("proposals %d", id)
	}
	return deltaDoc(api.IntakeRequest{}).Delta.Proposals, b.record("proposals %d", id)
}

func (b *apiBackend) IntakeDelta(_ context.Context, id int64) (api.IntakeDelta, error) {
	return *deltaDoc(api.IntakeRequest{}).Delta, b.record("delta %d", id)
}

// approvedTo is what approving proposals 10 to 13 did in the tracker.
var approvedTo = map[int64]*api.ProposalTracker{
	10: {Action: api.TrackerUpdated, Status: "Todo"},
	11: {Action: api.TrackerFollowUp, Status: "Done", FollowUp: "F11", Created: "BILL-30",
		Unassigned: "BILL-30 was left unassigned: the epic DEV-10 has no assignee"},
	14: {Action: api.TrackerCreated, Created: "BILL-31"},
	12: {Action: api.TrackerCommented, Drop: "Tax is shown."},
	13: {Action: api.TrackerUpdated, Told: true, Problem: "the read-back does not find the new one"},
}

func (b *apiBackend) ApproveProposal(_ context.Context, id int64, r api.ApproveRequest) (api.Proposal, error) {
	if id == 15 {
		return api.Proposal{ID: id, Kind: "edit", Ticket: "BILL-12", NewClause: "prd@v1.4#1.s1", State: "approved",
			Carried: "prd@v1.6#1.s1", Next: 16}, b.record("approve %d ticket=%s", id, r.Ticket)
	}
	if t, ok := approvedTo[id]; ok {
		return api.Proposal{ID: id, Intake: 4, Kind: "edit", Ticket: "BILL-12", OldClause: "prd@v1.3#1.s1", NewClause: "prd@v1.4#1.s1",
			State: "approved", Tracker: t}, b.record("approve %d ticket=%s", id, r.Ticket)
	}
	return api.Proposal{ID: id, Kind: "ticket", Ticket: r.Ticket, NewClause: "prd@v1.4#6.s1", State: "approved"},
		b.record("approve %d ticket=%s", id, r.Ticket)
}

func TestIntakeDeltaCommands(t *testing.T) {
	doc := writeDoc(t, "prd.md", "# x")
	tests := []struct {
		name     string
		args     []string
		empty    bool
		wantCall string
		wantOut  []string
	}{
		{name: "delta", args: []string{"intake", doc, "--epic", "DEV-10", "--delta-from", "v1.3"}, wantCall: "intake prd DEV-10 from=v1.3",
			wantOut: []string{"Took in prd v1.4 for DEV-10 as intake 4: 9 clauses, compared with v1.3.",
				"7 clauses unchanged keep their ledger entries.",
				"Changed:", "prd@v1.3#4.2.1.s1 -> prd@v1.4#4.2.1.s1", "was: Totals add up.", "now: Totals add up, less discounts.",
				"Added:", "prd@v1.4#6.s1  Invoices are emailed.",
				"Removed:", "prd@v1.3#5.s1  Scope: EU only.",
				"8  edit BILL-12", "9  new ticket for prd@v1.4#6.s1",
				"Recommended (nothing has changed in the tracker):",
				"prd@v1.4#4.2.1.s1 (BILL-12): new ticket, BILL-12 is already started",
				"prd@v1.3#5.s1: no work, no ticket carries it"}},
		{name: "carry", args: []string{"intake", "carry", "prd@v1.4#6.s1", "BILL-20"}, wantCall: "ledger prd@v1.4#6.s1 BILL-20 carried",
			wantOut: []string{"BILL-20 carries prd@v1.4#6.s1."}},
		{name: "carry remove", args: []string{"intake", "carry", "prd@v1.4#6.s1", "BILL-20", "--remove"}, wantCall: "ledger prd@v1.4#6.s1 BILL-20 carried remove",
			wantOut: []string{"BILL-20 no longer carries prd@v1.4#6.s1."}},
		{name: "proposals", args: []string{"intake", "proposals", "4"}, wantCall: "proposals 4",
			wantOut: []string{"8  edit BILL-12: prd@v1.3#4.2.1.s1 -> prd@v1.4#4.2.1.s1  proposed"}},
		{name: "no proposals", args: []string{"intake", "proposals", "4"}, empty: true, wantCall: "proposals 4", wantOut: []string{"No proposals."}},
		{name: "approve", args: []string{"intake", "approve", "9", "--ticket", "BILL-20"}, wantCall: "approve 9 ticket=BILL-20",
			wantOut: []string{"Approved proposal 9: BILL-20 carries prd@v1.4#6.s1."}},
		{name: "approve rewrites", args: []string{"intake", "approve", "10"}, wantCall: "approve 10 ticket=",
			wantOut: []string{"BILL-12 carries prd@v1.4#1.s1.", "Rewrote BILL-12's criteria in the tracker (Todo), read them back, and commented the change."}},
		{name: "approve follows up", args: []string{"intake", "approve", "11"}, wantCall: "approve 11 ticket=",
			wantOut: []string{"BILL-12 is started or finished (Done), so it was not edited.",
				"Created BILL-30 in the tracker.", "BILL-30 was left unassigned: the epic DEV-10 has no assignee"}},
		{name: "approve creates", args: []string{"intake", "approve", "14"}, wantCall: "approve 14 ticket=",
			wantOut: []string{"Approved proposal 14: BILL-12 carries prd@v1.4#1.s1.", "Created BILL-31 in the tracker."}},
		{name: "approve catches up", args: []string{"intake", "approve", "15"}, wantCall: "approve 15 ticket=",
			wantOut: []string{"Approved proposal 15: BILL-12 carries prd@v1.6#1.s1.",
				"A later version changed it again: proposal 16 asks BILL-12 to take that."}},
		{name: "approve removal", args: []string{"intake", "approve", "12"}, wantCall: "approve 12 ticket=",
			wantOut: []string{"Commented the change on BILL-12.", `Proposed dropping its criterion "Tax is shown."; nothing was deleted.`}},
		{name: "approve problem", args: []string{"intake", "approve", "13"}, wantCall: "approve 13 ticket=",
			wantOut: []string{"Its builder was told.", "Left for a person: the read-back does not find the new one"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &apiBackend{empty: tt.empty}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := b.lastCall(); got != tt.wantCall {
				t.Errorf("call = %q, want %q", got, tt.wantCall)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

func TestIntakeDeltaUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "carry", "prd@v1#1.s1"},
		{"intake", "carry", "prd@v1#1.s1", "--remove"},
		{"intake", "carry", "prd@v1#1.s1", "B-1", "--bogus"},
		{"intake", "proposals"},
		{"intake", "proposals", "x"},
		{"intake", "approve"},
		{"intake", "approve", "0"},
		{"intake", "approve", "1", "extra"},
	} {
		b := &apiBackend{}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage: %s", args, code, stderr)
		}
		if b.lastCall() != "" {
			t.Errorf("%v: called %q", args, b.lastCall())
		}
	}
}
