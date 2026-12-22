package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func (b *apiBackend) DecideDraft(_ context.Context, id int64, draft string, d api.DraftDecision) (api.Draft, error) {
	desc := ""
	if d.Description != nil {
		desc = " desc=" + *d.Description
	}
	if len(d.NotDependsOn) > 0 {
		desc += " not=" + strings.Join(d.NotDependsOn, "|")
	}
	return api.Draft{ID: draft, Summary: d.Title, State: d.Action}, b.record("decide %d %s %s %s %s %s%s",
		id, draft, d.Action, d.Title, strings.Join(d.Criteria, "|"), d.By, desc)
}

func (b *apiBackend) ApproveIntake(_ context.Context, id int64, o api.CreateOptions) (api.CreateResult, error) {
	return b.creation(), b.record("approve intake %d %s %s %s", id, o.By, o.Team, o.Pack)
}

func (b *apiBackend) CreateIntakeTickets(_ context.Context, id int64, o api.CreateOptions) (api.CreateResult, error) {
	return b.creation(), b.record("create intake %d %s %s %s", id, o.By, o.Team, o.Pack)
}

// creation is two tickets created and D3 dropped; with empty set, D2 is
// also created but held.
func (b *apiBackend) creation() api.CreateResult {
	r := api.CreateResult{Epic: "BILL-1", Created: []string{"BILL-2", "BILL-3"}, Unassigned: []string{"BILL-2 was left unassigned"}, Plan: `afm plan --project "BILL-1" --team BILL`,
		Drafts: []api.Draft{{ID: "D1", Summary: "Totals API", State: api.DraftCreated, Ticket: "BILL-2"}, {ID: "D3", State: api.DraftDropped}}}
	if b.empty {
		held := api.Draft{ID: "D2", Summary: "Show totals", State: api.DraftHeld, Ticket: "BILL-3", Problem: "BILL-3 was created but the tracker shows no acceptance criteria on it"}
		r.Drafts = append(r.Drafts, held)
		r.Held = []api.Draft{held}
	}
	return r
}

// waitingBackend's intake has D2 still waiting for a person.
type waitingBackend struct{ *apiBackend }

func (b *waitingBackend) IntakeDrafts(_ context.Context, id int64) ([]api.Draft, error) {
	return []api.Draft{
		{ID: "D1", Summary: "Totals API", State: api.DraftCreated, Ticket: "BILL-2", Clauses: []string{"prd@v1#4.s1"}},
		{ID: "D2", Summary: "Show totals", State: api.DraftWaiting, Clauses: []string{"prd@v1#4.s2", "prd@v1#4.s3"}},
	}, b.record("drafts %d", id)
}

// decidedBackend has no draft left waiting, as after the last decision
// created the tickets, one of them held.
type decidedBackend struct{ *apiBackend }

func (b *decidedBackend) IntakeDrafts(_ context.Context, id int64) ([]api.Draft, error) {
	return []api.Draft{{ID: "D1", State: api.DraftCreated, Ticket: "BILL-2"}, {ID: "D2", State: api.DraftHeld, Ticket: "BILL-3"}},
		b.record("drafts %d", id)
}

func TestIntakeDraftsCommands(t *testing.T) {
	tests := []struct {
		args []string
		call string
		out  []string
	}{
		{[]string{"intake", "drafts", "4"}, "drafts 4", []string{"D1", "created", "BILL-2", "Totals API", "D2", "draft", "prd@v1#4.s2, prd@v1#4.s3"}},
		{[]string{"intake", "drafts", "approve", "4"}, "approve intake 4 naresh  ", []string{"Created 2 tickets under BILL-1", "BILL-2  Totals API", "Dropped: D3", "BILL-2 was left unassigned", `afm plan --project "BILL-1" --team BILL`}},
		{[]string{"intake", "drafts", "approve", "4", "--team", "DEV", "--pack", "/p"}, "approve intake 4 naresh DEV /p", []string{"Created 2 tickets"}},
		{[]string{"intake", "drafts", "approve", "4", "D2"}, "decide 4 D2 approve   naresh", []string{"D2 approve"}},
		{[]string{"intake", "drafts", "drop", "4", "D3"}, "decide 4 D3 drop   naresh", []string{"D3 drop"}},
		{[]string{"intake", "drafts", "edit", "4", "D2", "--title", "Show the totals", "--criterion", "Net", "--criterion", "Gross"},
			"decide 4 D2 edit Show the totals Net|Gross naresh", []string{"D2 edit: Show the totals"}},
		{[]string{"intake", "drafts", "edit", "4", "D2", "--title", "Show the totals", "--criterion", "Net", "--description", "As a buyer."},
			"decide 4 D2 edit Show the totals Net naresh desc=As a buyer.", []string{"D2 edit: Show the totals"}},
		{[]string{"intake", "drafts", "edit", "4", "D2", "--title", "Show the totals", "--criterion", "Net", "--not-depends-on", "D1", "--not-depends-on", "D3"},
			"decide 4 D2 edit Show the totals Net naresh not=D1|D3", []string{"D2 edit: Show the totals"}},
		{[]string{"intake", "drafts", "create", "4", "--team", "BILL"}, "create intake 4 naresh BILL ", []string{"Created 2 tickets"}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := &waitingBackend{&apiBackend{}}
			stdout := runAsNaresh(t, b, tt.args)
			if !slices.Contains(b.seen(), tt.call) {
				t.Fatalf("calls %q, want %q among them", b.seen(), tt.call)
			}
			for _, w := range tt.out {
				if !strings.Contains(stdout, w) {
					t.Errorf("output lacks %q:\n%s", w, stdout)
				}
			}
		})
	}
}

// runAsNaresh runs args as the user naresh, failing unless they pass, and
// returns what they printed.
func runAsNaresh(t *testing.T, b api.Backend, args []string) string {
	t.Helper()
	a, stdout, stderr := apiApp(t, b)
	a.Getenv = func(k string) string {
		if k == "USER" {
			return "naresh"
		}
		return ""
	}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	return stdout.String()
}

func TestIntakeDraftsApproveReportsHeldTickets(t *testing.T) {
	b := &waitingBackend{&apiBackend{empty: true}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"intake", "drafts", "approve", "4"}); code != exitFailed {
		t.Fatalf("exit %d, want a failure while a ticket is held", code)
	}
	reportsHeld(t, stdout.String(), stderr.String())
}

func TestTheLastDecisionReportsHeldTickets(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "drafts", "approve", "4", "D1", "D2", "--team", "DEV"},
		{"intake", "drafts", "drop", "4", "D3"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			b := &decidedBackend{&apiBackend{empty: true}}
			a, stdout, stderr := apiApp(t, b)
			if code := a.Run(context.Background(), args); code != exitFailed {
				t.Fatalf("exit %d, want a failure while a ticket is held", code)
			}
			reportsHeld(t, stdout.String(), stderr.String())
			if last := b.seen()[len(b.seen())-1]; !strings.HasPrefix(last, "create intake 4") {
				t.Errorf("last call %q, want the creation result read", last)
			}
		})
	}
	// The team given with approve reaches the creation the last decision
	// reports.
	b := &decidedBackend{&apiBackend{}}
	runAsNaresh(t, b, []string{"intake", "drafts", "approve", "4", "D2", "--team", "DEV"})
	if last := b.seen()[len(b.seen())-1]; last != "create intake 4 naresh DEV " {
		t.Errorf("last call %q, want the creation asked with team DEV", last)
	}
}

// reportsHeld checks a command named the held BILL-3, its problem and the
// plan command, and failed saying a ticket is held.
func reportsHeld(t *testing.T, stdout, stderr string) {
	t.Helper()
	for _, w := range []string{"BILL-3 (D2)", "no acceptance criteria", `afm plan --project "BILL-1"`} {
		if !strings.Contains(stdout, w) {
			t.Errorf("output lacks %q:\n%s", w, stdout)
		}
	}
	if !strings.Contains(stderr, "1 ticket held") {
		t.Errorf("stderr %q, want it to say a ticket is held", stderr)
	}
}

func TestADecisionWithDraftsStillWaitingCreatesNothing(t *testing.T) {
	b := &waitingBackend{&apiBackend{}}
	runAsNaresh(t, b, []string{"intake", "drafts", "approve", "4", "D1"})
	if last := b.seen()[len(b.seen())-1]; last != "drafts 4" {
		t.Errorf("with a draft still waiting the last call is %q, want only the drafts read", last)
	}
}

func TestIntakeDraftsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"intake", "drafts"},
		{"intake", "drafts", "x"},
		{"intake", "drafts", "approve"},
		{"intake", "drafts", "approve", "x"},
		{"intake", "drafts", "drop", "4"},
		{"intake", "drafts", "edit", "4", "D1"},
		{"intake", "drafts", "edit", "4", "D1", "--title", "x"},
		{"intake", "drafts", "create", "0"},
		{"intake", "drafts", "create", "4", "D1"},
	} {
		b := &apiBackend{}
		a, _, _ := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage || len(b.seen()) != 0 {
			t.Errorf("%q: exit %d, calls %q; want usage and no call", args, code, b.seen())
		}
	}
}

// afm intake approve still approves a delta's proposal, as it did before
// drafts had commands.
func TestIntakeApproveStillApprovesAProposal(t *testing.T) {
	b := &apiBackend{}
	runAsNaresh(t, b, []string{"intake", "approve", "7"})
	if len(b.seen()) != 1 || strings.Contains(b.seen()[0], "approve intake") {
		t.Errorf("calls %q, want the proposal approved, not drafts", b.seen())
	}
}
