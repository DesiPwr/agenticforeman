package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// billing13 keeps prd-billing v1.3 with two clauses, BILL-12 carrying the
// first and the second marked nothing to build.
func billing13(t *testing.T, s *Store) IntakeDoc {
	t.Helper()
	ctx := context.Background()
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Format: "markdown"}, []IntakeClause{
		{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up."},
		{ID: "prd-billing@v1.3#4.2.2.s1", Requirement: "4.2.2", Sentence: 1, Text: "Tax shows."},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []LedgerEntry{
		{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-12", State: LedgerCarried},
		{Clause: "prd-billing@v1.3#4.2.2.s1", State: LedgerNothing, Reason: "already built"},
	} {
		if err := s.SetLedger(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestLedgerKeepsWhatCarriesEachClause(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	got, err := s.IntakeLedger(ctx, d.ID)
	want := []LedgerEntry{
		{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-12", State: LedgerCarried},
		{Clause: "prd-billing@v1.3#4.2.2.s1", State: LedgerNothing, Reason: "already built"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("IntakeLedger = %+v, %v; want %+v", got, err, want)
	}
	// Setting it again changes nothing.
	if err := s.SetLedger(ctx, want[0]); err != nil {
		t.Errorf("set again: %v", err)
	}
}

func TestLedgerRefusesUnknownClausesAndBadEntries(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	billing13(t, s)
	for _, e := range []LedgerEntry{
		{Clause: "prd-billing@v9#1.s1", Ticket: "BILL-1", State: LedgerCarried},
		{Clause: "prd-billing@v1.3#4.2.1.s1", State: LedgerCarried},
		{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-1", State: LedgerDeferred},
		{Clause: "prd-billing@v1.3#4.2.1.s1", State: LedgerDeferred},
		{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-1", State: "maybe"},
	} {
		if err := s.SetLedger(ctx, e); err == nil {
			t.Errorf("SetLedger(%+v) = nil, want an error", e)
		}
	}
}

// v1.4 keeps 4.2.2 word for word and rewords 4.2.1: 4.2.2's entry moves
// to v1.4, 4.2.1's stays on v1.3 with a proposal to edit BILL-12, which
// until approved carries a clause not at the latest version.
func TestIntakeDeltaCarriesUnchangedEntriesAndKeepsProposals(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	from := billing13(t, s)
	d, err := s.CreateIntakeDelta(ctx, IntakeDoc{Name: "prd-billing", Version: "1.4", Epic: "DEV-10", Format: "markdown", By: "ann"}, []IntakeClause{
		{ID: "prd-billing@v1.4#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up, less discounts."},
		{ID: "prd-billing@v1.4#4.2.2.s1", Requirement: "4.2.2", Sentence: 1, Text: "Tax shows."},
	}, IntakeDelta{From: from.ID, Keep: map[string]string{"prd-billing@v1.3#4.2.2.s1": "prd-billing@v1.4#4.2.2.s1"},
		Proposals: []IntakeProposal{{Kind: "edit", Ticket: "BILL-12", OldClause: "prd-billing@v1.3#4.2.1.s1",
			NewClause: "prd-billing@v1.4#4.2.1.s1", OldText: "Totals add up.", NewText: "Totals add up, less discounts."}}})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeltaFrom != "1.3" {
		t.Errorf("DeltaFrom = %q, want 1.3", d.DeltaFrom)
	}
	got, err := s.IntakeLedger(ctx, d.ID)
	if want := []LedgerEntry{{Clause: "prd-billing@v1.4#4.2.2.s1", State: LedgerNothing, Reason: "already built"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("v1.4 ledger = %+v, %v; want %+v", got, err, want)
	}
	ps, err := s.IntakeProposals(ctx, d.ID)
	if err != nil || len(ps) != 1 || ps[0].ID == 0 || ps[0].Ticket != "BILL-12" || ps[0].State != ProposalProposed || ps[0].DocID != d.ID {
		t.Fatalf("proposals = %+v, %v", ps, err)
	}
	stale, err := s.StaleClauses(ctx, "BILL-12")
	if want := []StaleClause{{Clause: "prd-billing@v1.3#4.2.1.s1", Doc: "prd-billing", Latest: "1.4"}}; err != nil || !slices.Equal(stale, want) {
		t.Errorf("StaleClauses = %+v, %v; want %+v", stale, err, want)
	}

	if err := s.ApproveProposal(ctx, ps[0].ID, "ann", ""); err != nil {
		t.Fatal(err)
	}
	if stale, err := s.StaleClauses(ctx, "BILL-12"); err != nil || len(stale) != 0 {
		t.Errorf("after approval StaleClauses = %+v, %v; want none", stale, err)
	}
	got, _ = s.IntakeLedger(ctx, d.ID)
	if len(got) != 2 || got[0] != (LedgerEntry{Clause: "prd-billing@v1.4#4.2.1.s1", Ticket: "BILL-12", State: LedgerCarried}) {
		t.Errorf("after approval v1.4 ledger = %+v", got)
	}
	if err := s.ApproveProposal(ctx, ps[0].ID, "ann", ""); !errors.Is(err, ErrDecided) {
		t.Errorf("approve twice: %v, want ErrDecided", err)
	}
}

// A ticket carrying only a clause the delta left unchanged carries it at
// the new version, so it is not stale; the old version keeps no entry for
// it to go stale on.
func TestIntakeDeltaLeavesATicketOnAnUnchangedClauseCurrent(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	from := billing13(t, s)
	if err := s.SetLedger(ctx, LedgerEntry{Clause: "prd-billing@v1.3#4.2.2.s1", Ticket: "BILL-13", State: LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateIntakeDelta(ctx, IntakeDoc{Name: "prd-billing", Version: "1.4", Epic: "DEV-10", Format: "markdown"}, []IntakeClause{
		{ID: "prd-billing@v1.4#4.2.2.s1", Requirement: "4.2.2", Sentence: 1, Text: "Tax shows."},
	}, IntakeDelta{From: from.ID, Keep: map[string]string{"prd-billing@v1.3#4.2.2.s1": "prd-billing@v1.4#4.2.2.s1"}}); err != nil {
		t.Fatal(err)
	}
	if stale, err := s.StaleClauses(ctx, "BILL-13"); err != nil || len(stale) != 0 {
		t.Errorf("BILL-13 stale = %+v, %v; want none: its clause did not change", stale, err)
	}
	if stale, err := s.StaleClauses(ctx, "BILL-12"); err != nil || len(stale) != 1 {
		t.Errorf("BILL-12 stale = %+v, %v; want its clause, which the new version dropped", stale, err)
	}
}

func TestIntakeDeltaRefusesAnOlderVersionThanTheLatest(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	from := billing13(t, s)
	if _, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd-billing", Version: "1.4", Epic: "DEV-10", Format: "markdown"}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateIntakeDelta(ctx, IntakeDoc{Name: "prd-billing", Version: "1.5", Epic: "DEV-10", Format: "markdown"}, nil,
		IntakeDelta{From: from.ID})
	if !errors.Is(err, ErrNotLatest) {
		t.Errorf("delta from v1.3 with v1.4 kept: %v, want ErrNotLatest", err)
	}
}

func TestApproveProposalOfEachKind(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	from := billing13(t, s)
	d, err := s.CreateIntakeDelta(ctx, IntakeDoc{Name: "prd-billing", Version: "1.4", Epic: "DEV-10", Format: "markdown"}, []IntakeClause{
		{ID: "prd-billing@v1.4#6.s1", Requirement: "6", Sentence: 1, Text: "Invoices are emailed."},
	}, IntakeDelta{From: from.ID, Proposals: []IntakeProposal{
		{Kind: "remove", Ticket: "BILL-12", OldClause: "prd-billing@v1.3#4.2.1.s1", OldText: "Totals add up."},
		{Kind: "ticket", NewClause: "prd-billing@v1.4#6.s1", NewText: "Invoices are emailed."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ps, _ := s.IntakeProposals(ctx, d.ID)
	if err := s.ApproveProposal(ctx, ps[1].ID, "ann", ""); err == nil {
		t.Error("approving a new ticket with none named: want an error")
	}
	for i, ticket := range []string{"", "BILL-20"} {
		if err := s.ApproveProposal(ctx, ps[i].ID, "ann", ticket); err != nil {
			t.Fatalf("approve %+v: %v", ps[i], err)
		}
	}
	if stale, _ := s.StaleClauses(ctx, "BILL-12"); len(stale) != 0 {
		t.Errorf("BILL-12 stale = %+v after its clause was removed", stale)
	}
	got, _ := s.IntakeLedger(ctx, d.ID)
	if want := []LedgerEntry{{Clause: "prd-billing@v1.4#6.s1", Ticket: "BILL-20", State: LedgerCarried}}; !slices.Equal(got, want) {
		t.Errorf("ledger = %+v, want %+v", got, want)
	}
	ps, _ = s.IntakeProposals(ctx, d.ID)
	if ps[1].State != ProposalApproved || ps[1].DecidedBy != "ann" || ps[1].Ticket != "BILL-20" {
		t.Errorf("approved proposal = %+v", ps[1])
	}
	if _, err := s.IntakeProposals(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("proposals of no intake: %v", err)
	}
	if err := s.ApproveProposal(ctx, 99, "ann", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("approve no proposal: %v", err)
	}
}
