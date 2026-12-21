package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A new version of a document none of whose drafts became tickets is
// taken in whole, as a first version is: it proposes nothing, the old
// version's drafts are dropped, and the new one is drafted.
func TestADeltaFromAVersionWithNoTicketsProposesNothing(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	writes := shopWrites(noQuestions)
	for k, v := range writes[intake.RoleDraft] {
		writes[intake.RoleDraft][k] = strings.ReplaceAll(v, "shop@v1.0", "shop@v1.1")
	}
	f.agents.writes = writes
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)

	e := f.epic(t)
	if e.Latest != "1.1" || len(e.Changes) != 0 {
		t.Fatalf("epic = %+v, changes %+v; want v1.1 with nothing proposed", e.EpicRow, e.Changes)
	}
	if v := e.Versions[len(e.Versions)-1]; v.DeltaFrom != "" {
		t.Errorf("v1.1 was taken in as a delta of v%s; want it whole", v.DeltaFrom)
	}
	var states []string
	for _, d := range e.Drafts {
		states = append(states, d.Version+"/"+d.ID+":"+d.State)
	}
	want := []string{"1.0/T1:dropped", "1.0/T2:dropped", "1.1/T1:draft", "1.1/T2:draft"}
	if !slices.Equal(states, want) {
		t.Errorf("drafts = %q; want %q", states, want)
	}
	if e.Stage != api.EpicDraftsReady || e.Waiting != 2 {
		t.Errorf("epic = %+v; want v1.1's two drafts waiting", e.EpicRow)
	}
	a := f.approveAll(t)
	if !slices.Equal(a.Created, []string{"SHOP-1", "SHOP-2"}) {
		t.Errorf("approve all = %+v; want only v1.1's two tickets", a)
	}
}

// A new-ticket change whose clause a created ticket already carries is not
// counted as waiting, and approve all skips it, saying why, rather than
// creating a duplicate.
func TestApproveAllSkipsAProposalWhoseClauseIsCarried(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	publishDoc(t, f.origin, strings.Replace(shopV10, "Version: 1.0", "Version: 1.1", 1)+"\n### 3 Ship\n\nOrders ship in a day.\n")
	checkNow(t, f.b)
	ctx := context.Background()
	if err := f.b.SetLedger(ctx, api.LedgerEntry{Clause: "shop@v1.1#3.s1", Ticket: "SHOP-9", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	e := f.epic(t)
	if e.Stage != api.EpicReadyToBuild || e.Waiting != 0 || len(e.Changes) != 0 {
		t.Errorf("epic = %+v, changes %+v; want ready to build with nothing waiting", e.EpicRow, e.Changes)
	}
	a := f.approveAll(t)
	if len(a.Created) != 0 || len(a.Problems) != 0 || len(a.Skipped) != 1 || !strings.Contains(a.Skipped[0], "SHOP-9") {
		t.Fatalf("approve all = %+v; want the change skipped, naming SHOP-9", a)
	}
	ps, err := f.b.IntakeProposals(ctx, e.Intake)
	if err != nil || len(ps) != 1 || ps[0].State != store.ProposalSuperseded || !strings.Contains(ps[0].Reason, "SHOP-9") {
		t.Errorf("proposals = %+v, %v; want it closed as superseded by SHOP-9", ps, err)
	}
	if _, err := f.tr.Get(ctx, "SHOP-3"); err == nil {
		t.Error("approve all created SHOP-3 for a clause SHOP-9 carries")
	}
}

// A person dismisses one change, then the rest, each with a reason; the
// tracker is not touched, and with nothing waiting the epic is watching.
func TestDismissEpicChanges(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	ctx := context.Background()
	before, err := f.tr.Get(ctx, "SHOP-1")
	if err != nil {
		t.Fatal(err)
	}
	publishDoc(t, f.origin, shopV11)
	checkNow(t, f.b)
	e := f.epic(t)
	if len(e.Changes) != 2 {
		t.Fatalf("changes = %+v; want two", e.Changes)
	}
	id := e.Changes[0].ID
	dismissOne(t, f, id)
	if e = f.epic(t); len(e.Changes) != 1 || e.Changes[0].ID == id {
		t.Fatalf("after one dismissal changes = %+v; want the other left", e.Changes)
	}
	d, err := f.b.DismissEpicChanges(ctx, shopEpic, "ann", "v1.1 is withdrawn")
	if err != nil || len(d.Dismissed) != 1 {
		t.Fatalf("DismissEpicChanges = %+v, %v; want the last one dismissed", d, err)
	}
	if e = f.epic(t); len(e.Changes) != 0 || e.Waiting != 0 || e.Stage != api.EpicReadyToBuild {
		t.Errorf("after dismissing all %+v, changes %+v; want ready to build", e.EpicRow, e.Changes)
	}
	after, err := f.tr.Get(ctx, "SHOP-1")
	if err != nil || after.Description != before.Description {
		t.Errorf("SHOP-1 changed in the tracker: %q, %v", after.Description, err)
	}
	ps, _ := f.b.IntakeProposals(ctx, e.Intake)
	for _, p := range ps {
		if p.State != store.ProposalDismissed || p.Reason == "" || p.DecidedBy != "ann" {
			t.Errorf("proposal = %+v; want dismissed by ann with a reason", p)
		}
	}
}

// dismissOne dismisses change id of the shop epic, after checking a blank
// reason and another epic are refused, and that it cannot be dismissed twice.
func dismissOne(t *testing.T, f *epicFixture, id int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.b.DismissEpicChange(ctx, shopEpic, id, "ann", " "); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("dismiss with no reason: %v, want ErrInvalid", err)
	}
	if _, err := f.b.DismissEpicChange(ctx, "NOPE-1", id, "ann", "not needed"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("dismiss under an unknown epic: %v, want ErrNotFound", err)
	}
	d, err := f.b.DismissEpicChange(ctx, shopEpic, id, "ann", "not needed")
	if err != nil || !slices.Equal(d.Dismissed, []int64{id}) {
		t.Fatalf("DismissEpicChange = %+v, %v; want %d dismissed", d, err, id)
	}
	if _, err := f.b.DismissEpicChange(ctx, shopEpic, id, "ann", "again"); !errors.Is(err, api.ErrConflict) {
		t.Errorf("dismiss twice: %v, want ErrConflict", err)
	}
}

// Starting the server closes, as superseded, open new-ticket proposals
// whose clauses a created ticket already carries.
func TestCloseCarriedProposals(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	publishDoc(t, f.origin, strings.Replace(shopV10, "Version: 1.0", "Version: 1.1", 1)+"\n### 3 Ship\n\nOrders ship in a day.\n")
	checkNow(t, f.b)
	ctx := context.Background()
	if err := f.b.SetLedger(ctx, api.LedgerEntry{Clause: "shop@v1.1#3.s1", Ticket: "SHOP-9", State: store.LedgerCarried}); err != nil {
		t.Fatal(err)
	}
	f.b.closeSettledProposals(ctx)
	e := f.epic(t)
	ps, err := f.b.IntakeProposals(ctx, e.Intake)
	if err != nil || len(ps) != 1 || ps[0].State != store.ProposalSuperseded {
		t.Errorf("proposals = %+v, %v; want it superseded", ps, err)
	}
}

// shopWithSource is the shop document at version with a third requirement
// citing its source as source.
func shopWithSource(version, source string) string {
	return strings.Replace(shopV10, "Version: 1.0", "Version: "+version, 1) + "\n### 3 Sources\n\n" + source + "\n"
}

// markedSource builds the shop epic's tickets, then takes in v1.1 adding a
// source citation the ledger marks nothing to build, and returns the epic.
func markedSource(t *testing.T) (*epicFixture, api.Epic) {
	t.Helper()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	f.approveAll(t)
	publishDoc(t, f.origin, shopWithSource("1.1", "Source: the ops handbook."))
	checkNow(t, f.b)
	if err := f.b.SetLedger(context.Background(), api.LedgerEntry{Clause: "shop@v1.1#3.s1", State: store.LedgerNothing,
		Reason: "a source citation"}); err != nil {
		t.Fatal(err)
	}
	return f, f.epic(t)
}

// A new-ticket change for a clause the ledger marks nothing to build is not
// waiting, so the epic is ready to build, and approve all closes it naming
// the mark and its reason rather than creating a ticket.
func TestApproveAllSkipsAProposalWhoseClauseIsMarked(t *testing.T) {
	t.Parallel()
	f, e := markedSource(t)
	if e.Stage != api.EpicReadyToBuild || e.Waiting != 0 || len(e.Changes) != 0 {
		t.Errorf("epic = %+v, changes %+v; want ready to build with nothing waiting", e.EpicRow, e.Changes)
	}
	a := f.approveAll(t)
	if len(a.Created) != 0 || len(a.Problems) != 0 || len(a.Skipped) != 1 || !strings.Contains(a.Skipped[0], "nothing to build") {
		t.Fatalf("approve all = %+v; want the change skipped, naming the mark", a)
	}
	ps, err := f.b.IntakeProposals(context.Background(), e.Intake)
	if err != nil || len(ps) != 1 || ps[0].State != store.ProposalSuperseded || !strings.Contains(ps[0].Reason, "a source citation") {
		t.Errorf("proposals = %+v, %v; want it closed with the mark's reason", ps, err)
	}
}

// The clean-up as the server starts closes a change for a deferred clause
// with the deferral's reason.
func TestCloseMarkedProposals(t *testing.T) {
	t.Parallel()
	f, e := markedSource(t)
	ctx := context.Background()
	if err := f.b.SetLedger(ctx, api.LedgerEntry{Clause: "shop@v1.1#3.s1", State: store.LedgerDeferred, Reason: "waits for v2"}); err != nil {
		t.Fatal(err)
	}
	f.b.closeSettledProposals(ctx)
	ps, err := f.b.IntakeProposals(ctx, e.Intake)
	if err != nil || len(ps) != 1 || ps[0].State != store.ProposalSuperseded || !strings.Contains(ps[0].Reason, "waits for v2") {
		t.Errorf("proposals = %+v, %v; want it superseded with the deferral's reason", ps, err)
	}
}

// A delta proposes no ticket for a clause marked nothing to build whose
// words changed only in case, spacing or punctuation, and the mark moves
// to the new version; a change in substance is proposed.
func TestADeltaKeepsAMarkedClauseUnchangedInSubstance(t *testing.T) {
	t.Parallel()
	f, _ := markedSource(t)
	ctx := context.Background()
	f.b.closeSettledProposals(ctx)
	publishDoc(t, f.origin, shopWithSource("1.2", "Source: the Ops handbook"))
	checkNow(t, f.b)
	e := f.epic(t)
	if ps, err := f.b.IntakeProposals(ctx, e.Intake); err != nil || len(ps) != 0 {
		t.Errorf("v1.2 proposals = %+v, %v; want none for a marked clause reworded in form only", ps, err)
	}
	if e.Stage != api.EpicReadyToBuild {
		t.Errorf("epic = %+v; want ready to build", e.EpicRow)
	}
	ledger, err := f.b.st.IntakeLedger(ctx, e.Intake)
	if err != nil || !slices.Contains(ledger, store.LedgerEntry{Clause: "shop@v1.2#3.s1", State: store.LedgerNothing, Reason: "a source citation"}) {
		t.Errorf("v1.2 ledger = %+v, %v; want the mark moved to shop@v1.2#3.s1", ledger, err)
	}
	publishDoc(t, f.origin, shopWithSource("1.3", "Source: the finance handbook."))
	checkNow(t, f.b)
	e = f.epic(t)
	ps, err := f.b.IntakeProposals(ctx, e.Intake)
	if err != nil || len(ps) != 1 || ps[0].Kind != store.ProposalNewTicket || ps[0].NewClause != "shop@v1.3#3.s1" {
		t.Errorf("v1.3 proposals = %+v, %v; want a new ticket for the clause changed in substance", ps, err)
	}
}
