package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

const (
	billing13 = "Version: 1.3\n\n### 4.2.1 Totals\n\nThe total is the sum of lines.\n\n### 4.2.2 Tax\n\nTax is shown.\n"
	billing14 = "Version: 1.4\n\n### 4.2.1 Totals\n\nThe total is the sum of lines, less discounts.\n\n### 4.2.2 Tax\n\nTax is shown.\n"
)

// deltaFixture keeps prd-billing v1.3, BILL-12 carrying 4.2.1 and BILL-13
// carrying 4.2.2, both built and merged in a finished run, BILL-12's
// builder session recorded; its tracker is a fake.
func deltaFixture(t *testing.T) (*backend, *fakeMover) {
	t.Helper()
	b := intakeBackend(t)
	ctx := context.Background()
	if _, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing13}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []api.LedgerEntry{
		{Clause: "prd-billing@v1.3#4.2.1.s1", Ticket: "BILL-12", State: store.LedgerCarried},
		{Clause: "prd-billing@v1.3#4.2.2.s1", Ticket: "BILL-13", State: store.LedgerCarried},
	} {
		if err := b.SetLedger(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	run := runWith(t, b.st, store.RunFinished,
		store.Ticket{Key: "BILL-12", State: scheduler.StateDone, Branch: "afm/bill-12", PR: 70},
		store.Ticket{Key: "BILL-13", State: scheduler.StateDone, Branch: "afm/bill-13", PR: 71})
	if err := b.st.SaveSession(ctx, store.Session{ID: "sess-12", RunID: run.ID, TicketKey: "BILL-12", Role: "builder", Runtime: "claude"}); err != nil {
		t.Fatal(err)
	}
	tr := &fakeMover{status: map[string]string{"BILL-12": "Done", "BILL-13": "Done"}}
	b.cfg.Queue = func() (ticketQueue, error) { return tr, nil }
	ed := &fakeEditor{tickets: map[string]tracker.Ticket{}}
	b.cfg.Editor = func() (ticketEditor, error) { return ed, nil }
	created, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "BILL", Statuses: []string{"Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	b.cfg.Creator = func(pack.Pack) (drafts.Tracker, error) { return created, nil }
	return b, tr
}

// One reworded clause: one proposed edit, to BILL-12 which carries it and
// to no other ticket; BILL-13's unchanged clause keeps its ledger entry;
// BILL-12, already built, is not moved, and the report asks for a new ticket.
func TestIntakeDeltaRewordedClause(t *testing.T) {
	t.Parallel()
	b, tr := deltaFixture(t)
	ctx := context.Background()
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14,
		DeltaFrom: "v1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if d.DeltaFrom != "1.3" || d.Delta == nil || d.Delta.Unchanged != 1 || len(d.Delta.Changed) != 1 || len(d.Delta.Added)+len(d.Delta.Removed) != 0 {
		t.Fatalf("delta = %+v %+v", d, d.Delta)
	}
	if c := d.Delta.Changed[0]; c.Old.ID != "prd-billing@v1.3#4.2.1.s1" || c.New.ID != "prd-billing@v1.4#4.2.1.s1" {
		t.Errorf("changed = %+v", c)
	}
	ps := d.Delta.Proposals
	if len(ps) != 1 || ps[0].Kind != "edit" || ps[0].Ticket != "BILL-12" || ps[0].ID == 0 || ps[0].State != "proposed" ||
		ps[0].NewText != "The total is the sum of lines, less discounts." {
		t.Errorf("proposals = %+v, want one edit to BILL-12", ps)
	}
	if got, want := reportLines(*d.Delta), []string{"4.2.1 new ticket BILL-12"}; !slices.Equal(got, want) {
		t.Errorf("report = %q, want %q", got, want)
	}
	if len(tr.moves)+len(tr.comments) != 0 {
		t.Errorf("tracker moves = %q, comments = %q; want none", tr.moves, tr.comments)
	}
	if rs, _ := b.st.ListResumes(ctx, "BILL-12"); len(rs) != 0 {
		t.Errorf("BILL-12 resumes = %+v, want none", rs)
	}
	held, err := staleHeld(ctx, b.st, []string{"BILL-12", "BILL-13"})
	if err != nil || len(held) != 1 || !strings.Contains(held["BILL-12"], "prd-billing@v1.3#4.2.1.s1") {
		t.Errorf("held from planning = %+v, %v; want BILL-12 only, not BILL-13 on its unchanged clause", held, err)
	}
	cs, err := b.IntakeClauses(ctx, d.ID)
	if err != nil || len(cs) != 2 || len(cs[0].Ledger) != 0 ||
		!slices.Equal(cs[1].Ledger, []api.LedgerEntry{{Clause: "prd-billing@v1.4#4.2.2.s1", Ticket: "BILL-13", State: "carried"}}) {
		t.Errorf("v1.4 clauses = %+v, %v; want only 4.2.2 carried, by BILL-13", cs, err)
	}
}

// A delta inherits the repo its previous version was reviewed against,
// unless it is given one of its own.
func TestIntakeDeltaInheritsTheRepo(t *testing.T) {
	t.Parallel()
	b := intakeBackend(t)
	ctx := context.Background()
	repo, other := t.TempDir(), t.TempDir()
	if _, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Format: "markdown", Text: billing13, Repo: repo}); err != nil {
		t.Fatal(err)
	}
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Format: "markdown", Text: billing14, DeltaFrom: "1.3"})
	if err != nil || d.Repo != repo {
		t.Fatalf("delta = %+v, %v; want repo %s inherited", d, err, repo)
	}
	v15 := strings.Replace(billing14, "1.4", "1.5", 1)
	d, err = b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Format: "markdown", Text: v15, DeltaFrom: "1.4", Repo: other})
	if err != nil || d.Repo != other {
		t.Errorf("delta = %+v, %v; want its own repo %s", d, err, other)
	}
}

func TestIntakeDeltaRefusals(t *testing.T) {
	t.Parallel()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	r := api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.2"}
	if _, err := b.Intake(ctx, r); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("delta from an unknown version: %v, want ErrNotFound", err)
	}
	r.DeltaFrom = "1.3"
	if _, err := b.Intake(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Text, r.Version = strings.Replace(billing14, "1.4", "1.5", 1), ""
	if _, err := b.Intake(ctx, r); !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "v1.4") {
		t.Errorf("delta from v1.3 with v1.4 kept: %v, want a conflict naming v1.4", err)
	}
}

func TestApproveProposalThroughTheBackend(t *testing.T) {
	t.Parallel()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.ApproveProposal(ctx, d.Delta.Proposals[0].ID, api.ApproveRequest{By: "ann"})
	if err != nil || p.State != "approved" || p.DecidedBy != "ann" || p.Decided.IsZero() {
		t.Fatalf("ApproveProposal = %+v, %v", p, err)
	}
	if _, err := b.ApproveProposal(ctx, p.ID, api.ApproveRequest{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("approve twice: %v, want ErrConflict", err)
	}
	if _, err := b.ApproveProposal(ctx, 99, api.ApproveRequest{By: "ann"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("approve none: %v, want ErrNotFound", err)
	}
	ps, err := b.IntakeProposals(ctx, d.ID)
	if err != nil || len(ps) != 1 || ps[0].State != "approved" {
		t.Errorf("IntakeProposals = %+v, %v", ps, err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: "prd-billing@v1.4#4.2.1.s1", State: "carried"}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("carried with no ticket: %v, want ErrInvalid", err)
	}
	if err := b.SetLedger(ctx, api.LedgerEntry{Clause: "nope@v1#1.s1", Ticket: "B-1", State: "carried"}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("unknown clause: %v, want ErrNotFound", err)
	}
}

// A delta's summary reads back from its intake, so its page shows what
// changed after the answer to the delta itself is gone; a document taken
// in fresh has none.
func TestIntakeDeltaReadsBack(t *testing.T) {
	t.Parallel()
	b, _ := deltaFixture(t)
	ctx := context.Background()
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billing14, DeltaFrom: "1.3", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.IntakeDelta(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.From != "1.3" || got.Unchanged != 1 || len(got.Changed) != 1 || len(got.Added)+len(got.Removed) != 0 {
		t.Fatalf("delta = %+v", got)
	}
	if c := got.Changed[0]; c.Old.ID != "prd-billing@v1.3#4.2.1.s1" || c.New.ID != "prd-billing@v1.4#4.2.1.s1" {
		t.Errorf("changed = %+v", c)
	}
	if len(got.Proposals) != 1 || got.Proposals[0].Ticket != "BILL-12" || len(got.Report) != 1 {
		t.Errorf("proposals = %+v, report = %+v", got.Proposals, got.Report)
	}
	docs, err := b.IntakeDocs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first := docs[len(docs)-1].ID
	if _, err := b.IntakeDelta(ctx, first); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("delta of v1.3 = %v, want ErrNotFound: it was taken in fresh", err)
	}
	if _, err := b.IntakeDelta(ctx, 999); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("delta of 999 = %v, want ErrNotFound", err)
	}
}
