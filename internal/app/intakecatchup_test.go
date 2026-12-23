package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// billingText is prd-billing v1.minor with 4.2.1 and 4.2.2 worded so.
func billingText(minor int, totals, tax string) string {
	return fmt.Sprintf("Version: 1.%d\n\n### 4.2.1 Totals\n\n%s\n\n### 4.2.2 Tax\n\n%s\n", minor, totals, tax)
}

// takeIn keeps each text as the next version from v1.10, as a delta of the
// one before, running after once each is kept.
func takeIn(t *testing.T, b *backend, texts []string, after func(minor int)) {
	t.Helper()
	for i, text := range texts {
		minor := 10 + i
		r := api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: text}
		if i > 0 {
			r.DeltaFrom = fmt.Sprintf("1.%d", minor-1)
		}
		if _, err := b.Intake(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		after(minor)
	}
}

// versions takes in v1.10 to v1.17, BILL-12 carrying both clauses of v1.10,
// each clause's wording at each minor given by totals and tax.
func versions(t *testing.T, b *backend, totals, tax func(minor int) string) {
	t.Helper()
	var texts []string
	for minor := 10; minor <= 17; minor++ {
		texts = append(texts, billingText(minor, totals(minor), tax(minor)))
	}
	takeIn(t, b, texts, func(minor int) {
		if minor == 10 {
			carry(t, b, billClause(10, 1))
			carry(t, b, billClause(10, 2))
		}
	})
}

// changes words a clause as first before version minor at, as then from it on.
func changes(at int, first, then func(int) string) func(int) string {
	return func(minor int) string {
		if minor < at {
			return first(minor)
		}
		return then(minor)
	}
}

func words(s string) func(int) string { return func(int) string { return s } }

func billClause(minor, req int) string {
	return fmt.Sprintf("prd-billing@v1.%d#4.2.%d.s1", minor, req)
}

// carry records BILL-12 carrying clause.
func carry(t *testing.T, b *backend, clause string) {
	t.Helper()
	if err := b.SetLedger(context.Background(), api.LedgerEntry{Clause: clause, Ticket: "BILL-12", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
}

func catchUpFixture(t *testing.T) (*backend, *fakeEditor) {
	t.Helper()
	b := intakeBackend(t)
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{
		"BILL-12": {Key: "BILL-12", Description: "## Acceptance criteria\n\n* Sum of lines.\n* Tax is shown.\n"},
	}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	return b, ed
}

// openProposals are every intake's undecided proposals, oldest intake first.
func openProposals(t *testing.T, b *backend) []api.Proposal {
	t.Helper()
	docs, err := b.IntakeDocs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(docs)
	var out []api.Proposal
	for _, d := range docs {
		ps, err := b.IntakeProposals(context.Background(), d.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			if p.State == store.ProposalProposed {
				out = append(out, p)
			}
		}
	}
	return out
}

func approveChange(t *testing.T, b *backend, id int64) api.Proposal {
	t.Helper()
	p, err := b.ApproveProposal(context.Background(), id, api.ApproveRequest{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func carriedBy(t *testing.T, b *backend, ticket string) []string {
	t.Helper()
	got, err := b.st.TicketClauses(context.Background(), ticket)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// planRefuses is whether afm plan leaves ticket out for stale clauses.
func planRefuses(t *testing.T, b *backend, ticket string) bool {
	t.Helper()
	_, left, err := leaveOutStale(context.Background(), b.st, []plan.Ticket{{Key: ticket}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return len(left) != 0
}

// A clause that changed once, several versions ago, is carried at the latest
// version after its one proposal is approved.
func TestApprovingARetagTakesTheTicketToTheLatestVersion(t *testing.T) {
	t.Parallel()
	b, ed := catchUpFixture(t)
	versions(t, b, changes(11, words("Sum of lines."), words("Sum of lines, less discounts.")), words("Tax is shown."))
	open := openProposals(t, b)
	if len(open) != 1 || open[0].Ticket != "BILL-12" || open[0].NewClause != billClause(11, 1) {
		t.Fatalf("open = %+v, want the one edit to v1.11", open)
	}
	p := approveChange(t, b, open[0].ID)
	if got, want := carriedBy(t, b, "BILL-12"), []string{billClause(17, 1), billClause(17, 2)}; !slices.Equal(got, want) {
		t.Errorf("carried = %q, want %q", got, want)
	}
	if p.Carried != billClause(17, 1) || p.Next != 0 {
		t.Errorf("approved = carried %q next %d, want v1.17 and no next", p.Carried, p.Next)
	}
	if planRefuses(t, b, "BILL-12") {
		t.Error("plan refuses BILL-12")
	}
	if d := ed.tickets["BILL-12"].Description; !strings.Contains(d, "less discounts") {
		t.Errorf("description = %q, want the new wording", d)
	}
}

// A clause that changes again is proposed for that step once the earlier one
// is approved, and the new-ticket proposal drafted while no ticket carried it
// is closed.
func TestALaterChangeIsProposedOnceTheEarlierOneIsApproved(t *testing.T) {
	t.Parallel()
	b, _ := catchUpFixture(t)
	totals := changes(13,
		changes(11, words("Sum of lines."), words("Sum of lines, less discounts.")),
		words("Sum of lines, less discounts and credits."))
	versions(t, b, totals, words("Tax is shown."))
	p := approveChange(t, b, openProposals(t, b)[0].ID)
	if got := carriedBy(t, b, "BILL-12"); !slices.Contains(got, billClause(12, 1)) {
		t.Errorf("carried = %q, want 4.2.1 at v1.12, before the next change", got)
	}
	if !planRefuses(t, b, "BILL-12") {
		t.Error("plan takes BILL-12 while a later change waits")
	}
	open := openProposals(t, b)
	if len(open) != 1 || open[0].ID != p.Next || open[0].Kind != "edit" || open[0].Ticket != "BILL-12" ||
		open[0].OldClause != billClause(12, 1) || open[0].NewClause != billClause(13, 1) ||
		open[0].NewText != "Sum of lines, less discounts and credits." {
		t.Fatalf("open = %+v, want only the edit from v1.12 to v1.13", open)
	}
	approveChange(t, b, open[0].ID)
	if got := carriedBy(t, b, "BILL-12"); !slices.Contains(got, billClause(17, 1)) {
		t.Errorf("carried = %q, want 4.2.1 at v1.17", got)
	}
}

// Approving every open proposal leaves nothing stale: two clauses changing at
// different versions, one of them twice.
func TestApprovingEveryOpenProposalLeavesThePlanNothingStale(t *testing.T) {
	t.Parallel()
	b, _ := catchUpFixture(t)
	totals := changes(15,
		changes(11, words("Sum of lines."), words("Sum of lines, net.")),
		words("Sum of lines, gross."))
	versions(t, b, totals, changes(16, words("Tax is shown."), words("Tax is hidden.")))
	for n := 0; ; n++ {
		open := openProposals(t, b)
		if len(open) == 0 {
			break
		}
		if n > 10 {
			t.Fatalf("proposals never run out: %+v", open)
		}
		approveChange(t, b, open[0].ID)
	}
	if planRefuses(t, b, "BILL-12") {
		t.Error("plan refuses BILL-12")
	}
	if got, want := carriedBy(t, b, "BILL-12"), []string{billClause(17, 1), billClause(17, 2)}; !slices.Equal(got, want) {
		t.Errorf("carried = %q, want %q", got, want)
	}
}

// A clause removed in a later version is proposed as a removal.
func TestALaterRemovalIsProposed(t *testing.T) {
	t.Parallel()
	b, _ := catchUpFixture(t)
	texts := []string{
		billingText(10, "Sum of lines.", "Tax is shown."),
		billingText(11, "Sum of lines, net.", "Tax is shown."),
		"Version: 1.12\n\n### 4.2.2 Tax\n\nTax is shown.\n",
	}
	takeIn(t, b, texts, func(minor int) {
		if minor == 10 {
			carry(t, b, billClause(10, 1))
		}
	})
	approveChange(t, b, openProposals(t, b)[0].ID)
	open := openProposals(t, b)
	if len(open) != 1 || open[0].Kind != "remove" || open[0].OldClause != billClause(11, 1) {
		t.Fatalf("open = %+v, want the removal of the v1.11 clause", open)
	}
	approveChange(t, b, open[0].ID)
	if got := carriedBy(t, b, "BILL-12"); len(got) != 0 {
		t.Errorf("carried = %q, want none", got)
	}
}

// A step already proposed for the ticket is not proposed a second time.
func TestAStepAlreadyProposedIsNotAskedTwice(t *testing.T) {
	t.Parallel()
	b, _ := catchUpFixture(t)
	var texts []string
	for i, w := range []string{"Sum of lines.", "Sum of lines, net.", "Sum of lines, net.", "Sum of lines, gross."} {
		texts = append(texts, billingText(10+i, w, "Tax is shown."))
	}
	takeIn(t, b, texts, func(minor int) {
		if minor == 10 || minor == 12 {
			carry(t, b, billClause(minor, 1))
		}
	})
	open := openProposals(t, b)
	if len(open) != 2 {
		t.Fatalf("open = %+v, want the v1.11 and v1.13 edits", open)
	}
	approveChange(t, b, open[0].ID)
	if got := openProposals(t, b); len(got) != 1 || got[0].ID != open[1].ID {
		t.Errorf("open = %+v, want only the v1.13 edit already there", got)
	}
}

// The follow-up to a built ticket carries the change at the latest version it
// holds for, and is itself asked to take a later change.
func TestAFollowUpCatchesUpToo(t *testing.T) {
	t.Parallel()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{"BILL-12": {Key: "BILL-12", Status: "Done"}}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	v15 := strings.Replace(billing14, "1.4", "1.5", 1)
	v16 := strings.Replace(strings.Replace(billing14, "1.4", "1.6", 1), "discounts", "credits", 1)
	var first api.IntakeDoc
	for i, r := range []struct{ from, text string }{{"1.3", billing14}, {"1.4", v15}, {"1.5", v16}} {
		d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: r.text, DeltaFrom: r.from})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = d
		}
	}
	p := approveChange(t, b, first.Delta.Proposals[0].ID)
	if p.Tracker == nil || p.Tracker.Created == "" || p.Tracker.Problem != "" {
		t.Fatalf("tracker = %+v, want a follow-up", p.Tracker)
	}
	want := []string{"prd-billing@v1.5#4.2.1.s1"}
	if got := carriedBy(t, b, p.Tracker.Created); !slices.Equal(got, want) {
		t.Errorf("follow-up carries %q, want %q", got, want)
	}
	var asked []string
	for _, o := range openProposals(t, b) {
		if o.Kind == "edit" && o.OldClause == want[0] {
			asked = append(asked, o.Ticket)
		}
	}
	if !slices.Contains(asked, p.Tracker.Created) || !slices.Contains(asked, "BILL-12") {
		t.Errorf("v1.6 change asked of %q, want BILL-12 and %s", asked, p.Tracker.Created)
	}
}
