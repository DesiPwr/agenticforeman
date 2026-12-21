package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/drafts"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

const (
	clause1 = "prd-billing@v1.3#4.2.1.s1"
	clause2 = "prd-billing@v1.3#4.2.1.s2"
)

// teamTracker is the file tracker, noting the team each ticket is created
// in, as the tracker adapter is asked.
type teamTracker struct {
	*filetracker.Tracker
	teams []string
}

func (t *teamTracker) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	t.teams = append(t.teams, nt.Team)
	nt.Team = ""                     // the file tracker has one team, its prefix
	return t.Tracker.Create(ctx, nt) //nolint:wrapcheck // a test double
}

type draftFixture struct {
	b       *backend
	id      int64
	tr      *teamTracker
	use     drafts.Tracker // what Creator hands out; tr unless a test swaps it
	opened  int
	trackEr error
}

func newDraftFixture(t *testing.T, approval string) *draftFixture {
	t.Helper()
	ctx := context.Background()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "BILL", Statuses: []string{"Todo", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	f := &draftFixture{tr: &teamTracker{Tracker: ft}}
	f.use = f.tr
	p := pack.Default()
	p.Tracker.Team = "BILL"
	p.Statuses.Ready = "Todo"
	p.Approval.Drafts = approval
	f.b = newBackend(st, backendConfig{StorePath: filepath.Join(t.TempDir(), "afm.db"), Pack: p,
		Creator: func(pack.Pack) (drafts.Tracker, error) {
			f.opened++
			return f.use, f.trackEr
		}})
	t.Cleanup(f.b.Close)
	d, err := f.b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "Billing v1", Format: "markdown", Text: billingPRD})
	if err != nil {
		t.Fatal(err)
	}
	f.id = d.ID
	return f
}

func billDrafts() intake.Drafts {
	return intake.Drafts{Tickets: []intake.DraftTicket{
		{ID: "D1", Title: "Totals API", Kind: "foundation", Repo: "api", Size: "M", Criteria: []string{"Net, tax and gross"}, Clauses: []string{clause1}},
		{ID: "D2", Title: "Show totals", Kind: "consumer", Repo: "web", Size: "S", Criteria: []string{"The page shows them"},
			DependsOn: []string{"D1"}, Clauses: []string{clause2}},
		{ID: "D3", Title: "Export", Kind: "consumer", Repo: "api", Size: "S", Criteria: []string{"CSV"}, Clauses: []string{clause1}},
	}}
}

func (f *draftFixture) save(t *testing.T, ds intake.Drafts) {
	t.Helper()
	approval, err := drafts.ParseApproval(f.b.cfg.Pack.Approval.Drafts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.saveDrafts(context.Background(), f.id, ds, intake.Ledger{}, approval); err != nil {
		t.Fatal(err)
	}
}

func TestNothingReachesTheTrackerBeforeApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	f.save(t, billDrafts())
	ds, err := f.b.IntakeDrafts(ctx, f.id)
	if err != nil || len(ds) != 3 || ds[0].State != api.DraftWaiting || ds[1].Summary != "Show totals" || ds[1].Kind != "consumer" {
		t.Fatalf("drafts = %+v, %v", ds, err)
	}
	if _, err := f.b.CreateIntakeTickets(ctx, f.id, api.CreateOptions{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("create before approval: %v, want ErrConflict", err)
	}
	if f.opened != 0 {
		t.Error("the tracker was opened before any approval")
	}
	if _, err := f.tr.Get(ctx, "BILL-1"); !errors.Is(err, tracker.ErrNotFound) {
		t.Fatalf("a ticket exists before approval: %v", err)
	}
}

func TestApprovalWithADroppedDraftCreatesTheRest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	f.save(t, billDrafts())
	edited, err := f.b.DecideDraft(ctx, f.id, "D2", api.DraftDecision{Action: api.DraftEdit, Title: "Show the totals", Criteria: []string{"Net", "Gross"}, By: "ann"})
	if err != nil || edited.Summary != "Show the totals" || edited.State != api.DraftWaiting {
		t.Fatalf("edit = %+v, %v", edited, err)
	}
	if d, err := f.b.DecideDraft(ctx, f.id, "D3", api.DraftDecision{Action: api.DraftDrop, By: "ann"}); err != nil || d.State != api.DraftDropped {
		t.Fatalf("drop = %+v, %v", d, err)
	}
	res, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{By: "ann"})
	if err != nil {
		t.Fatalf("ApproveIntake: %v", err)
	}
	if res.Epic != "Billing v1" || len(res.Created) != 2 || len(res.Held) != 0 || res.Plan != `afm plan --project "Billing v1" --team BILL` {
		t.Fatalf("result = %+v", res)
	}
	set, err := f.tr.ListReady(ctx, tracker.Query{Project: "Billing v1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 1 || len(set.Blocked) != 1 || set.Blocked[0].Title != "Show the totals" {
		t.Errorf("tracker has %+v, want D1 ready and the edited D2 blocked by it", set)
	}
	ds, err := f.b.IntakeDrafts(ctx, f.id)
	if err != nil || ds[0].Ticket == "" || ds[1].Ticket == "" || ds[2].Ticket != "" || ds[2].State != api.DraftDropped {
		t.Fatalf("drafts after creation = %+v, %v", ds, err)
	}
	if _, err := f.b.DecideDraft(ctx, f.id, "D1", api.DraftDecision{Action: api.DraftDrop, By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Errorf("dropping a created ticket: %v, want ErrConflict", err)
	}
}

// A drafted ticket's description and dependency reasons are kept, shown on
// the draft, editable through the API, and written into the ticket beside
// its Repo and Size lines; the read-back still finds its criteria and
// clauses.
func TestDraftDescriptionReachesTheTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	ds := billDrafts()
	ds.Tickets[1].Description = "## Story\n\nAs a buyer, I want totals, so that I know what I pay."
	ds.Tickets[1].Reasons = map[string]string{"D1": "the totals endpoint"}
	f.save(t, ds)
	got, err := f.b.IntakeDrafts(ctx, f.id)
	if err != nil || got[0].Description != "" || got[1].Description != ds.Tickets[1].Description ||
		got[1].DependsOnReasons["D1"] != "the totals endpoint" || got[0].DependsOnReasons == nil {
		t.Fatalf("drafts = %+v, %v", got, err)
	}

	// An edit without a description keeps it; one with a description
	// replaces it.
	kept, err := f.b.DecideDraft(ctx, f.id, "D2", api.DraftDecision{Action: api.DraftEdit, Title: "Show totals", Criteria: []string{"Net"}})
	if err != nil || kept.Description != ds.Tickets[1].Description {
		t.Fatalf("edit without a description = %+v, %v", kept, err)
	}
	desc := "## Story\n\nAs a clerk, I want totals."
	edited, err := f.b.DecideDraft(ctx, f.id, "D2", api.DraftDecision{Action: api.DraftEdit, Title: "Show totals", Criteria: []string{"Net"}, Description: &desc})
	if err != nil || edited.Description != desc || edited.State != api.DraftWaiting {
		t.Fatalf("edit = %+v, %v", edited, err)
	}

	res, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{By: "ann"})
	if err != nil || len(res.Held) != 0 {
		t.Fatalf("ApproveIntake = %+v, %v", res, err)
	}
	tk, err := f.tr.Get(ctx, res.Drafts[1].Ticket)
	if err != nil {
		t.Fatal(err)
	}
	want := "Repo: web\nSize: S\n\n" + desc + "\n\n## Depends on\n\n* " + res.Drafts[0].Ticket + ": the totals endpoint\n\n## Acceptance criteria\n\n* Net\n"
	if !strings.HasPrefix(tk.Description, want) || !slices.Equal(drafts.ClauseIDs(tk.Description), []string{clause2}) {
		t.Errorf("ticket body:\n%s\nwant it to start\n%s", tk.Description, want)
	}
}

// The ledger links each clause to the ticket that carries it.
func TestCreatedTicketsCarryTheirClausesInTheLedger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, pack.ApprovalAuto)
	f.save(t, billDrafts())
	res, err := f.b.CreateIntakeTickets(ctx, f.id, api.CreateOptions{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	l, err := f.b.IntakeLedger(ctx, f.id)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string][]string{}
	for _, r := range l.Rows {
		keys[r.Clause.ID] = r.Tickets
	}
	d1, d2, d3 := res.Drafts[0].Ticket, res.Drafts[1].Ticket, res.Drafts[2].Ticket
	if !slices.Equal(keys[clause1], []string{d1, d3}) || !slices.Equal(keys[clause2], []string{d2}) {
		t.Errorf("ledger tickets %v, want %s and %s on %s, %s on %s", keys, d1, d3, clause1, d2, clause2)
	}
}

// The --team given reaches the tracker's create call; without it the pack's
// team is used.
func TestCreationUsesTheTeamGiven(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	f.save(t, billDrafts())
	if _, err := f.b.DecideDraft(ctx, f.id, "D3", api.DraftDecision{Action: api.DraftDrop}); err != nil {
		t.Fatal(err)
	}
	res, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{By: "ann", Team: "DEV"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.tr.teams, []string{"DEV", "DEV"}) || !strings.Contains(res.Plan, "--team DEV") {
		t.Errorf("created in teams %q, plan %q; want DEV for both", f.tr.teams, res.Plan)
	}

	g := newDraftFixture(t, pack.ApprovalAuto)
	g.save(t, billDrafts())
	if _, err := g.b.CreateIntakeTickets(ctx, g.id, api.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.tr.teams, []string{"BILL", "BILL", "BILL"}) {
		t.Errorf("created in teams %q, want the pack's BILL", g.tr.teams)
	}
}

func TestTheLastDecisionCreates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, pack.ApprovalHuman)
	ds := billDrafts()
	ds.Tickets = ds.Tickets[:2]
	f.save(t, ds)
	if d, err := f.b.DecideDraft(ctx, f.id, "D1", api.DraftDecision{Action: api.DraftApprove, By: "ann"}); err != nil || d.State != api.DraftApproved {
		t.Fatalf("approve D1 = %+v, %v", d, err)
	}
	if f.opened != 0 {
		t.Fatal("created while D2 waits")
	}
	d, err := f.b.DecideDraft(ctx, f.id, "D2", api.DraftDecision{Action: api.DraftApprove, By: "ann"})
	if err != nil || d.State != api.DraftCreated || d.Ticket == "" {
		t.Fatalf("approve D2 = %+v, %v; want it created", d, err)
	}
}

// Under auto approval, drafting creates the tickets at once.
func TestAutoApprovalCreatesOnDrafting(t *testing.T) {
	t.Parallel()
	agents := &intakeAgents{writes: draftWrites(clause1)}
	p := pack.Default()
	p.Tracker.Team, p.Statuses.Ready, p.Approval.Drafts = "BILL", "Todo", pack.ApprovalAuto
	b, id := draftBackend(t, agents, p)
	ft, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "BILL", Statuses: []string{"Todo"}})
	if err != nil {
		t.Fatal(err)
	}
	b.cfg.Creator = func(pack.Pack) (drafts.Tracker, error) { return &teamTracker{Tracker: ft}, nil }
	d, err := draftNow(context.Background(), b, id, api.IntakeDraftRequest{Repo: t.TempDir()})
	if err != nil {
		t.Fatalf("IntakeDraft: %v", err)
	}
	if d.Creation == nil || len(d.Creation.Created) != 1 || d.Creation.Epic != "DEV-10" {
		t.Fatalf("creation = %+v, want the one draft created under DEV-10", d.Creation)
	}
}

func TestCreationFailureIsKeptAndRetried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, pack.ApprovalAuto)
	f.save(t, billDrafts())
	f.trackEr = errors.New("no LINEAR_API_KEY")
	if _, err := f.b.CreateIntakeTickets(ctx, f.id, api.CreateOptions{}); err == nil || !strings.Contains(err.Error(), "LINEAR_API_KEY") {
		t.Fatalf("err = %v, want the tracker's", err)
	}
	ds, err := f.b.IntakeDrafts(ctx, f.id)
	if err != nil || ds[0].State != api.DraftApproved {
		t.Fatalf("drafts kept as %+v, %v", ds, err)
	}
	f.trackEr = nil
	res, err := f.b.CreateIntakeTickets(ctx, f.id, api.CreateOptions{By: "ann"})
	if err != nil || len(res.Created) != 3 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
	// Once tickets exist, drafting again would lose their keys.
	approval, _ := drafts.ParseApproval(pack.ApprovalAuto)
	if _, err := f.b.saveDrafts(ctx, f.id, billDrafts(), intake.Ledger{}, approval); err == nil {
		t.Error("redrafting after tickets exist succeeded, want a refusal")
	}
}

// losesCriteria keeps every ticket but loses its criteria heading.
type losesCriteria struct{ *teamTracker }

func (l losesCriteria) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	nt.Description = strings.ReplaceAll(nt.Description, "## Acceptance criteria", "")
	return l.teamTracker.Create(ctx, nt)
}

func TestAHeldTicketIsReported(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, pack.ApprovalAuto)
	f.use = losesCriteria{f.tr}
	ds := billDrafts()
	ds.Tickets = ds.Tickets[:1]
	f.save(t, ds)
	res, err := f.b.CreateIntakeTickets(ctx, f.id, api.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Held) != 1 || !strings.Contains(res.Held[0].Problem, "no acceptance criteria") || len(res.Created) != 1 {
		t.Fatalf("result = %+v, want the one ticket created and held", res)
	}
	kept, _ := f.b.IntakeDrafts(ctx, f.id)
	if kept[0].State != api.DraftHeld || kept[0].Problem == "" {
		t.Errorf("kept as %+v, want held with its problem", kept[0])
	}
}

func TestDraftLookupsMiss(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	if _, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("an intake with no drafts: %v, want ErrNotFound", err)
	}
	if _, err := f.b.DecideDraft(ctx, f.id+9, "D1", api.DraftDecision{Action: api.DraftApprove}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("an unknown intake: %v, want ErrNotFound", err)
	}
	f.save(t, billDrafts())
	if _, err := f.b.DecideDraft(ctx, f.id, "D9", api.DraftDecision{Action: api.DraftApprove}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("an unknown draft: %v, want ErrNotFound", err)
	}
	if _, err := f.b.DecideDraft(ctx, f.id, "D1", api.DraftDecision{Action: api.DraftEdit, Title: "x"}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("an edit with no criteria: %v, want ErrInvalid", err)
	}
	if _, err := f.b.DecideDraft(ctx, f.id, "D1", api.DraftDecision{Action: "maybe"}); !errors.Is(err, api.ErrInvalid) {
		t.Errorf("an unknown action: %v, want ErrInvalid", err)
	}
}

// TestADroppedDraftsDependentIsUnlinkedAndCreated: dropping a draft another
// depends on refuses creation until an edit removes the dependency.
func TestADroppedDraftsDependentIsUnlinkedAndCreated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newDraftFixture(t, "")
	f.save(t, billDrafts())
	if _, err := f.b.DecideDraft(ctx, f.id, "D1", api.DraftDecision{Action: api.DraftDrop, By: "ann"}); err != nil {
		t.Fatal(err)
	}
	edit := api.DraftDecision{Action: api.DraftEdit, Title: "Show totals", Criteria: []string{"Net"}, By: "ann"}
	if d, err := f.b.DecideDraft(ctx, f.id, "D2", edit); err != nil || !slices.Equal(d.DependsOn, []string{"D1"}) {
		t.Fatalf("an edit that names no dependency = %+v, %v; want D1 kept", d, err)
	}
	bad := edit
	bad.Title, bad.NotDependsOn = "Changed", []string{"D3"}
	if _, err := f.b.DecideDraft(ctx, f.id, "D2", bad); !errors.Is(err, api.ErrInvalid) {
		t.Fatalf("removing a dependency D2 does not have: %v, want ErrInvalid", err)
	}
	if _, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{By: "ann"}); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("approve with D1 dropped: %v, want ErrConflict", err)
	}
	edit.NotDependsOn = []string{"D1"}
	if _, err := f.b.DecideDraft(ctx, f.id, "D2", edit); err != nil {
		t.Fatal(err)
	}
	ds, err := f.b.IntakeDrafts(ctx, f.id)
	if err != nil || len(ds[1].DependsOn) != 0 || ds[1].Summary != "Show totals" {
		t.Fatalf("D2 as kept = %+v, %v; want no dependency", ds[1], err)
	}
	res, err := f.b.ApproveIntake(ctx, f.id, api.CreateOptions{By: "ann"})
	if err != nil || len(res.Created) != 2 {
		t.Fatalf("approve after the edit = %+v, %v; want two tickets", res, err)
	}
	set, err := f.tr.ListReady(ctx, tracker.Query{Project: "Billing v1", State: "Todo"})
	if err != nil || len(set.Ready) != 2 || len(set.Blocked) != 0 {
		t.Errorf("tracker has %+v, %v; want both ready and neither blocked", set, err)
	}
}
