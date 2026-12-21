package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestIntakeDraftsAreKeptInOrderAndReplaced(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	drafts := []IntakeDraft{
		{ID: "T1", Summary: "Money type", Kind: "foundation", Repo: "api", Size: "S",
			Criteria: []string{"Rounds to cents"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "T2", Summary: "Show totals", Kind: "consumer", Repo: "web", Size: "M",
			Criteria: []string{"Shows net", "Shows tax"}, DependsOn: []string{"T1"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
	}
	marks := []LedgerEntry{{Clause: "prd-billing@v1.3#4.2.2.s1", State: LedgerDeferred, Reason: "phase 2"}}
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, marks); err != nil {
		t.Fatalf("SaveIntakeDrafts: %v", err)
	}
	got, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || len(got) != 2 || got[1].Summary != "Show totals" || got[1].Size != "M" ||
		!slices.Equal(got[1].Criteria, drafts[1].Criteria) || !slices.Equal(got[1].DependsOn, []string{"T1"}) ||
		!slices.Equal(got[0].Clauses, drafts[0].Clauses) || len(got[0].DependsOn) != 0 {
		t.Fatalf("IntakeDrafts = %+v, %v", got, err)
	}
	ledger, err := s.IntakeLedger(ctx, d.ID)
	if err != nil || !slices.Contains(ledger, LedgerEntry{Clause: "prd-billing@v1.3#4.2.2.s1", State: LedgerDeferred, Reason: "phase 2"}) {
		t.Errorf("ledger = %+v, %v; want the deferral the stage wrote", ledger, err)
	}

	// Drafting again replaces the drafts.
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts[:1], nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.IntakeDrafts(ctx, d.ID); len(got) != 1 {
		t.Errorf("after redraft = %+v, want one draft", got)
	}
}

// A draft's description and dependency reasons are kept as drafted, and a
// person's edit to the description is kept with the rest of the draft.
func TestIntakeDraftsKeepTheirDescriptionAndReasons(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	drafts := []IntakeDraft{
		{ID: "T1", Summary: "Money type", Kind: "foundation", Repo: "api", Size: "S",
			Criteria: []string{"Rounds to cents"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "T2", Summary: "Show totals", Kind: "consumer", Repo: "web", Size: "M", Description: "## Story\n\nAs a buyer.",
			Criteria: []string{"Shows net"}, DependsOn: []string{"T1"}, Reasons: map[string]string{"T1": "the Money type"},
			Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
	}
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || got[0].Description != "" || len(got[0].Reasons) != 0 ||
		got[1].Description != "## Story\n\nAs a buyer." || got[1].Reasons["T1"] != "the Money type" {
		t.Fatalf("IntakeDrafts = %+v, %v", got, err)
	}
	got[1].Description = "As a seller."
	if err := s.UpdateIntakeDrafts(ctx, d.ID, got[1:]); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.IntakeDrafts(ctx, d.ID); again[1].Description != "As a seller." || again[1].Reasons["T1"] != "the Money type" {
		t.Errorf("after edit = %+v", again[1])
	}
}

func TestIntakeDraftsKeepTheirStateAndTicket(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	drafts := []IntakeDraft{
		{ID: "T1", Summary: "Money type", Kind: "foundation", Repo: "api", Size: "S",
			Criteria: []string{"Rounds to cents"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "T2", Summary: "Show tax", Kind: "consumer", Repo: "web", Size: "M", State: "approved",
			Criteria: []string{"Shows tax"}, Clauses: []string{"prd-billing@v1.3#4.2.2.s1"}},
	}
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || got[0].State != "draft" || got[1].State != "approved" {
		t.Fatalf("states = %+v, %v; want draft (the default) and approved", got, err)
	}

	got[0].State, got[0].Summary, got[0].DecidedBy = "approved", "Money", "ann"
	got[1].State, got[1].Ticket, got[1].URL, got[1].Problem = "held", "BILL-30", "https://t/BILL-30", "no criteria"
	if err := s.UpdateIntakeDrafts(ctx, d.ID, got); err != nil {
		t.Fatalf("UpdateIntakeDrafts: %v", err)
	}
	again, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || again[0].Summary != "Money" || again[0].State != "approved" || again[0].DecidedBy != "ann" ||
		again[1].Ticket != "BILL-30" || again[1].URL != "https://t/BILL-30" || again[1].Problem != "no criteria" {
		t.Fatalf("after the update = %+v, %v", again, err)
	}
	// An update naming nobody keeps who decided.
	again[0].DecidedBy = ""
	if err := s.UpdateIntakeDrafts(ctx, d.ID, again[:1]); err != nil {
		t.Fatal(err)
	}
	if kept, _ := s.IntakeDrafts(ctx, d.ID); kept[0].DecidedBy != "ann" {
		t.Errorf("decided by %q after an update naming nobody, want ann", kept[0].DecidedBy)
	}
	// A draft with a ticket carries its clauses in the ledger.
	ledger, err := s.IntakeLedger(ctx, d.ID)
	if err != nil || !slices.Contains(ledger, LedgerEntry{Clause: "prd-billing@v1.3#4.2.2.s1", Ticket: "BILL-30", State: LedgerCarried}) {
		t.Errorf("ledger = %+v, %v; want 4.2.2.s1 carried by BILL-30", ledger, err)
	}

	// Once a draft is a ticket, drafting again would lose its key.
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, nil); !errors.Is(err, ErrExists) {
		t.Errorf("redraft after a ticket exists: %v, want ErrExists", err)
	}
	if err := s.UpdateIntakeDrafts(ctx, d.ID, []IntakeDraft{{ID: "T9"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating a draft the intake lacks: %v, want ErrNotFound", err)
	}
}

func TestIntakeDraftsRefuse(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	if _, err := s.IntakeDrafts(ctx, d.ID+9); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
	if err := s.SaveIntakeDrafts(ctx, d.ID+9, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("save to an unknown intake: %v, want ErrNotFound", err)
	}
	// A deferral without a reason is refused, and nothing is kept.
	bad := []LedgerEntry{{Clause: "prd-billing@v1.3#4.2.2.s1", State: LedgerDeferred}}
	drafts := []IntakeDraft{{ID: "T1", Summary: "s", Kind: "consumer", Repo: "web", Size: "S",
		Criteria: []string{"c"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}}}
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("deferred without a reason: %v, want ErrInvalid", err)
	}
	if got, _ := s.IntakeDrafts(ctx, d.ID); len(got) != 0 {
		t.Errorf("drafts after a refused save = %+v, want none", got)
	}
}

// A follow-up joins an intake's drafts after the rest, even once some are
// in the tracker; its id may not be used twice.
func TestAddIntakeDraftAppends(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	clauses := []string{"prd-billing@v1.3#4.2.1.s1"}
	if err := s.SaveIntakeDrafts(ctx, d.ID, []IntakeDraft{{ID: "T1", Summary: "Totals", Criteria: []string{"Sums"}, Clauses: clauses}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateIntakeDrafts(ctx, d.ID, []IntakeDraft{{ID: "T1", Summary: "Totals", Criteria: []string{"Sums"}, State: "created", Ticket: "BILL-9"}}); err != nil {
		t.Fatal(err)
	}
	f := IntakeDraft{ID: "F1", Summary: "Follow-up", Criteria: []string{"Sums less discounts"}, DependsOn: []string{"BILL-9"}, Clauses: clauses}
	if err := s.AddIntakeDraft(ctx, d.ID, f); err != nil {
		t.Fatalf("AddIntakeDraft: %v", err)
	}
	got, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || len(got) != 2 || got[1].ID != "F1" || got[1].State != DraftWaiting || !slices.Equal(got[1].DependsOn, []string{"BILL-9"}) {
		t.Fatalf("IntakeDrafts = %+v, %v", got, err)
	}
	if err := s.AddIntakeDraft(ctx, d.ID, f); !errors.Is(err, ErrExists) {
		t.Errorf("same id again: %v, want ErrExists", err)
	}
	if err := s.AddIntakeDraft(ctx, 999, f); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown intake: %v, want ErrNotFound", err)
	}
}

// A picked-ticket run reads the repo each ticket was drafted for, so a
// ticket is never built in another repo's run.
func TestTicketReposNamesTheRepoEachTicketWasDraftedFor(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	drafts := []IntakeDraft{
		{ID: "T1", Summary: "Money type", Repo: "api", Criteria: []string{"c"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "T2", Summary: "Show totals", Repo: "web", Criteria: []string{"c"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "T3", Summary: "Not created", Repo: "web", Criteria: []string{"c"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
	}
	if err := s.SaveIntakeDrafts(ctx, d.ID, drafts, nil); err != nil {
		t.Fatal(err)
	}
	drafts[0].State, drafts[0].Ticket = "created", "BILL-1"
	drafts[1].State, drafts[1].Ticket = "held", "BILL-2"
	if err := s.UpdateIntakeDrafts(ctx, d.ID, drafts[:2]); err != nil {
		t.Fatal(err)
	}
	got, err := s.TicketRepos(ctx, []string{"BILL-1", "BILL-2", "OTHER-9"})
	if err != nil {
		t.Fatalf("TicketRepos: %v", err)
	}
	if len(got) != 2 || got["BILL-1"] != "api" || got["BILL-2"] != "web" {
		t.Errorf("TicketRepos = %v; want BILL-1 api and BILL-2 web, nothing for a ticket no intake drafted", got)
	}
	if got, err := s.TicketRepos(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no keys: %v, %v; want none", got, err)
	}
}

// A ticket that existed before afm is kept as a created draft with where its
// criteria came from, and its clauses are carried by it in the ledger, both
// as it is added and once they are linked later.
func TestExistingTicketsAreKeptAndCarryTheirClauses(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	d := billing13(t, s)
	one, two := "prd-billing@v1.3#4.2.1.s1", "prd-billing@v1.3#4.2.2.s1"
	if err := s.AddExistingTicket(ctx, d.ID, IntakeDraft{ID: "BILL-7", Summary: "Totals", Ticket: "BILL-7", State: "created",
		Criteria: []string{"Sums"}, CriteriaSource: "recovered", Clauses: []string{one}}); err != nil {
		t.Fatalf("AddExistingTicket: %v", err)
	}
	got, err := s.IntakeDrafts(ctx, d.ID)
	if err != nil || len(got) != 1 || got[0].CriteriaSource != "recovered" || got[0].Ticket != "BILL-7" || got[0].Linked {
		t.Fatalf("drafts = %+v, %v; want BILL-7 with its criteria recovered, not linked yet", got, err)
	}
	if n := carriedBy(t, s, d.ID, "BILL-7"); n != 1 {
		t.Errorf("%d clauses carried by BILL-7 once added; want 1", n)
	}
	if err := s.CarryClauses(ctx, d.ID, "BILL-7", []string{one, two}); err != nil {
		t.Fatalf("CarryClauses: %v", err)
	}
	got, _ = s.IntakeDrafts(ctx, d.ID)
	if n := carriedBy(t, s, d.ID, "BILL-7"); !slices.Equal(got[0].Clauses, []string{one, two}) || n != 2 || !got[0].Linked {
		t.Errorf("clauses = %q, %d carried, linked %t; want both carried by BILL-7 and it linked", got[0].Clauses, n, got[0].Linked)
	}
	if err := s.AddExistingTicket(ctx, d.ID, IntakeDraft{ID: "BILL-7", Ticket: "BILL-7", State: "created"}); !errors.Is(err, ErrExists) {
		t.Errorf("adding BILL-7 twice = %v; want ErrExists", err)
	}
	if err := s.CarryClauses(ctx, d.ID, "BILL-9", []string{one}); !errors.Is(err, ErrNotFound) {
		t.Errorf("carrying for an unknown draft = %v; want ErrNotFound", err)
	}
}

func carriedBy(t *testing.T, s *Store, id int64, key string) int {
	t.Helper()
	ledger, err := s.IntakeLedger(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ledger {
		if e.Ticket == key && e.State == LedgerCarried {
			n++
		}
	}
	return n
}
