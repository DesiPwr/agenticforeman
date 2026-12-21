package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// billing14 keeps prd-billing v1.4 as a delta of v1.3 adding three clauses,
// each with an open proposal for a new ticket, and returns the delta and
// its proposals.
func billing14(t *testing.T, s *Store) (IntakeDoc, []IntakeProposal) {
	t.Helper()
	ctx := context.Background()
	from := billing13(t, s)
	d, err := s.CreateIntakeDelta(ctx, IntakeDoc{Name: "prd-billing", Version: "1.4", Epic: "DEV-10", Format: "markdown"}, []IntakeClause{
		{ID: "prd-billing@v1.4#6.s1", Requirement: "6", Sentence: 1, Text: "Invoices are emailed."},
		{ID: "prd-billing@v1.4#7.s1", Requirement: "7", Sentence: 1, Text: "Receipts are kept."},
		{ID: "prd-billing@v1.4#8.s1", Requirement: "8", Sentence: 1, Text: "Source: the finance handbook."},
	}, IntakeDelta{From: from.ID, Proposals: []IntakeProposal{
		{Kind: ProposalNewTicket, NewClause: "prd-billing@v1.4#6.s1", NewText: "Invoices are emailed."},
		{Kind: ProposalNewTicket, NewClause: "prd-billing@v1.4#7.s1", NewText: "Receipts are kept."},
		{Kind: ProposalNewTicket, NewClause: "prd-billing@v1.4#8.s1", NewText: "Source: the finance handbook."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := s.IntakeProposals(ctx, d.ID)
	if err != nil || len(ps) != 3 {
		t.Fatalf("proposals = %+v, %v", ps, err)
	}
	return d, ps
}

// Drafting a version whose draft carries a clause with an open new-ticket
// proposal closes that proposal as superseded, naming the draft; a clause
// no draft carries keeps its proposal open.
func TestDraftingSupersedesAMatchingProposal(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, ps := billing14(t, s)
	if err := s.SaveIntakeDrafts(ctx, d.ID, []IntakeDraft{{ID: "T1", Summary: "Email invoices", Criteria: []string{"Invoices are emailed."},
		Clauses: []string{"prd-billing@v1.4#6.s1"}}}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.IntakeProposals(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].State != ProposalSuperseded || !strings.Contains(got[0].Reason, "T1") || got[0].DecidedBy != "afm" || got[0].DecidedAt.IsZero() {
		t.Errorf("proposal %d = %+v; want superseded by draft T1", ps[0].ID, got[0])
	}
	if got[1].State != ProposalProposed {
		t.Errorf("proposal %d = %+v; want it still open: no draft carries its clause", ps[1].ID, got[1])
	}
}

// Drafting that marks a clause nothing to build closes its open new-ticket
// proposal as superseded, naming the mark and its reason; a carried clause's
// proposal is closed by its draft, and an uncarried one stays open.
func TestDraftingSupersedesAProposalForAMarkedClause(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, _ := billing14(t, s)
	if err := s.SaveIntakeDrafts(ctx, d.ID, []IntakeDraft{{ID: "T1", Summary: "Email invoices", Criteria: []string{"Invoices are emailed."},
		Clauses: []string{"prd-billing@v1.4#6.s1"}}}, []LedgerEntry{
		{Clause: "prd-billing@v1.4#8.s1", State: LedgerNothing, Reason: "a source citation"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.IntakeProposals(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].State != ProposalSuperseded || !strings.Contains(got[0].Reason, "T1") {
		t.Errorf("carried proposal = %+v; want superseded by draft T1", got[0])
	}
	if got[1].State != ProposalProposed {
		t.Errorf("uncarried proposal = %+v; want it still open", got[1])
	}
	p := got[2]
	if p.State != ProposalSuperseded || p.DecidedBy != "afm" || !strings.Contains(p.Reason, "nothing to build") ||
		!strings.Contains(p.Reason, "a source citation") || !strings.Contains(p.Reason, "prd-billing@v1.4#8.s1") {
		t.Errorf("marked proposal = %+v; want superseded by the ledger's mark, with its reason", p)
	}
}

// A person dismisses a proposal with a reason, once; with no reason it is
// refused and stays open.
func TestDismissProposal(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	_, ps := billing14(t, s)
	if err := s.DismissProposal(ctx, ps[0].ID, "ann", "  "); !errors.Is(err, ErrInvalid) {
		t.Errorf("dismiss with no reason: %v, want ErrInvalid", err)
	}
	if err := s.DismissProposal(ctx, ps[0].ID, "ann", "duplicate of BILL-20"); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetProposal(ctx, ps[0].ID)
	if err != nil || p.State != ProposalDismissed || p.Reason != "duplicate of BILL-20" || p.DecidedBy != "ann" {
		t.Errorf("dismissed proposal = %+v, %v", p, err)
	}
	if err := s.DismissProposal(ctx, ps[0].ID, "ann", "again"); !errors.Is(err, ErrDecided) {
		t.Errorf("dismiss twice: %v, want ErrDecided", err)
	}
	if err := s.DismissProposal(ctx, 999, "ann", "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss an unknown proposal: %v, want ErrNotFound", err)
	}
	if err := s.ApproveProposal(ctx, ps[0].ID, "ann", "BILL-30"); !errors.Is(err, ErrDecided) {
		t.Errorf("approve a dismissed proposal: %v, want ErrDecided", err)
	}
}

// The clean-up closes, as superseded, each open new-ticket proposal whose
// clause a created ticket already carries, naming it, and leaves the rest.
func TestSupersedeCarriedProposals(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, ps := billing14(t, s)
	if err := s.SetLedger(ctx, LedgerEntry{Clause: "prd-billing@v1.4#7.s1", Ticket: "BILL-21", State: LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	closed, err := s.SupersedeSettledProposals(ctx)
	if err != nil || len(closed) != 1 || closed[0].ID != ps[1].ID {
		t.Fatalf("SupersedeSettledProposals = %+v, %v; want proposal %d closed", closed, err, ps[1].ID)
	}
	got, _ := s.IntakeProposals(ctx, d.ID)
	if got[1].State != ProposalSuperseded || !strings.Contains(got[1].Reason, "BILL-21") {
		t.Errorf("carried proposal = %+v; want superseded by BILL-21", got[1])
	}
	if got[0].State != ProposalProposed {
		t.Errorf("uncarried proposal = %+v; want it still open", got[0])
	}
	if again, err := s.SupersedeSettledProposals(ctx); err != nil || len(again) != 0 {
		t.Errorf("second clean-up = %+v, %v; want nothing left to close", again, err)
	}
}

// The clean-up also closes a proposal whose clause the ledger marks
// deferred, with the deferral's reason, and leaves an uncarried one open.
func TestSupersedeProposalsForAMarkedClause(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d, ps := billing14(t, s)
	if err := s.SetLedger(ctx, LedgerEntry{Clause: "prd-billing@v1.4#8.s1", State: LedgerDeferred, Reason: "waits for v2 of the API"}); err != nil {
		t.Fatal(err)
	}
	closed, err := s.SupersedeSettledProposals(ctx)
	if err != nil || len(closed) != 1 || closed[0].ID != ps[2].ID {
		t.Fatalf("SupersedeSettledProposals = %+v, %v; want proposal %d closed", closed, err, ps[2].ID)
	}
	got, _ := s.IntakeProposals(ctx, d.ID)
	if got[2].State != ProposalSuperseded || !strings.Contains(got[2].Reason, "deferred") || !strings.Contains(got[2].Reason, "waits for v2 of the API") {
		t.Errorf("deferred proposal = %+v; want superseded naming the deferral and its reason", got[2])
	}
	for _, p := range got[:2] {
		if p.State != ProposalProposed {
			t.Errorf("uncarried proposal = %+v; want it still open", p)
		}
	}
}

// CarriedBy names the tickets carrying a clause, none for one no ticket
// carries.
func TestCarriedBy(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	billing13(t, s)
	ctx := context.Background()
	if got, err := s.CarriedBy(ctx, "prd-billing@v1.3#4.2.1.s1"); err != nil || len(got) != 1 || got[0] != "BILL-12" {
		t.Errorf("CarriedBy = %q, %v; want BILL-12", got, err)
	}
	if got, err := s.CarriedBy(ctx, "prd-billing@v1.3#4.2.2.s1"); err != nil || len(got) != 0 {
		t.Errorf("CarriedBy of a clause marked nothing = %q, %v; want none", got, err)
	}
}
