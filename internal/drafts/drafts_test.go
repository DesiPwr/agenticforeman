package drafts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

func openTracker(t *testing.T) *filetracker.Tracker {
	t.Helper()
	tr, err := filetracker.New(t.TempDir(), filetracker.Config{
		Prefix: "BILL", Statuses: []string{"Backlog", "Todo", "Done"}, Done: []string{"Done"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

var target = Target{Project: "BILL-1", Status: "Todo"}

func three() []Draft {
	return []Draft{
		{ID: "D1", Summary: "Invoice totals API", Repo: "api", Size: "M", Criteria: []string{"Totals are net, tax and gross"},
			Clauses: []string{"prd-billing@v1.3#4.2.1.s1"}},
		{ID: "D2", Summary: "Show totals", Repo: "web", Size: "S", Criteria: []string{"The page shows the totals"},
			DependsOn: []string{"D1"}, Clauses: []string{"prd-billing@v1.3#4.2.1.s2", "prd-billing@v1.3#4.2.2.s1"}},
		{ID: "D3", Summary: "Export totals", Repo: "api", Size: "S", Criteria: []string{"A CSV export"},
			Clauses: []string{"prd-billing@v1.3#4.3.s1"}},
	}
}

func TestArriveFollowsTheApprovalSetting(t *testing.T) {
	for _, tt := range []struct {
		setting Approval
		want    State
	}{{ApprovalHuman, StateDraft}, {ApprovalAuto, StateApproved}} {
		for _, d := range Arrive(three(), tt.setting) {
			if d.State != tt.want {
				t.Errorf("%s under %q: state %q, want %q", d.ID, tt.setting, d.State, tt.want)
			}
		}
	}
}

func TestParseApproval(t *testing.T) {
	for in, want := range map[string]Approval{"": ApprovalHuman, "human": ApprovalHuman, "auto": ApprovalAuto} {
		got, err := ParseApproval(in)
		if err != nil || got != want {
			t.Errorf("ParseApproval(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseApproval("sometimes"); err == nil {
		t.Error("ParseApproval(sometimes) succeeded, want an error")
	}
}

func TestDecisions(t *testing.T) {
	tests := []struct {
		name  string
		from  State
		do    func(*Draft) error
		want  State
		fails bool
	}{
		{"approve a draft", StateDraft, Approve, StateApproved, false},
		{"approve a dropped draft", StateDropped, Approve, StateApproved, false},
		{"drop a draft", StateDraft, Drop, StateDropped, false},
		{"drop an approved draft", StateApproved, Drop, StateDropped, false},
		{"approve a created ticket", StateCreated, Approve, StateCreated, true},
		{"drop a created ticket", StateCreated, Drop, StateCreated, true},
		{"drop a held ticket", StateHeld, Drop, StateHeld, true},
		{"edit an approved draft", StateApproved, func(d *Draft) error { return Edit(d, "New", []string{"It works"}, nil) }, StateDraft, false},
		{"edit a created ticket", StateCreated, func(d *Draft) error { return Edit(d, "New", []string{"It works"}, nil) }, StateCreated, true},
		{"edit to no criteria", StateDraft, func(d *Draft) error { return Edit(d, "New", []string{" "}, nil) }, StateDraft, true},
		{"edit to no summary", StateDraft, func(d *Draft) error { return Edit(d, " ", []string{"It works"}, nil) }, StateDraft, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := three()[0]
			d.State = tt.from
			err := tt.do(&d)
			if (err != nil) != tt.fails {
				t.Fatalf("err = %v, want failure %v", err, tt.fails)
			}
			if d.State != tt.want {
				t.Errorf("state %q, want %q", d.State, tt.want)
			}
		})
	}
}

func TestErrorKinds(t *testing.T) {
	created := three()[0]
	created.State, created.Ticket = StateCreated, "BILL-2"
	open := three()[0]
	for _, tt := range []struct {
		name string
		err  error
		want error
	}{
		{"approve a ticket", Approve(&created), ErrInTracker},
		{"drop a ticket", Drop(&created), ErrInTracker},
		{"edit a ticket", Edit(&created, "x", []string{"y"}, nil), ErrInTracker},
		{"edit to no title", Edit(&open, "", []string{"y"}, nil), ErrBadEdit},
		{"edit to no criteria", Edit(&open, "x", nil, nil), ErrBadEdit},
	} {
		if !errors.Is(tt.err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, tt.err, tt.want)
		}
	}
	all := Arrive(three(), ApprovalAuto)
	all[0].State = StateDropped
	if _, err := Create(context.Background(), openTracker(t), target, all); !errors.Is(err, ErrNotReady) {
		t.Errorf("a dependency on a dropped draft: %v, want ErrNotReady", err)
	}
	if _, err := Create(context.Background(), openTracker(t), target, Arrive(three(), ApprovalHuman)); !errors.Is(err, ErrNotReady) {
		t.Errorf("undecided drafts: %v, want ErrNotReady too", err)
	}
}

func TestReady(t *testing.T) {
	if err := Ready(target, Arrive(three(), ApprovalAuto)); err != nil {
		t.Errorf("approved drafts: %v, want ready", err)
	}
	if err := Ready(target, Arrive(three(), ApprovalHuman)); !errors.Is(err, ErrUndecided) {
		t.Errorf("waiting drafts: %v, want ErrUndecided", err)
	}
}

func TestCheck(t *testing.T) {
	if err := Check(three()); err != nil {
		t.Fatalf("Check of whole drafts: %v", err)
	}
	for _, tt := range []struct {
		name   string
		change func([]Draft) []Draft
		want   string
	}{
		{"none", func([]Draft) []Draft { return nil }, "no drafts"},
		{"no id", func(ds []Draft) []Draft { ds[0].ID = ""; return ds }, "id"},
		{"no title", func(ds []Draft) []Draft { ds[0].Summary = " "; return ds }, "title"},
		{"no criteria", func(ds []Draft) []Draft { ds[0].Criteria = nil; return ds }, "criteria"},
		{"no clauses", func(ds []Draft) []Draft { ds[0].Clauses = nil; return ds }, "clauses"},
		{"a repeated id", func(ds []Draft) []Draft { ds[1].ID = "D1"; return ds }, "twice"},
	} {
		if err := Check(tt.change(three())); err == nil || !strings.Contains(err.Error(), tt.want) || !errors.Is(err, ErrBadEdit) {
			t.Errorf("%s: %v, want ErrBadEdit naming %q", tt.name, err, tt.want)
		}
	}
}

func TestEditChangesSummaryAndCriteria(t *testing.T) {
	d := three()[0]
	if err := Edit(&d, "  Totals API  ", []string{" Net ", "", "Gross"}, nil); err != nil {
		t.Fatal(err)
	}
	if d.Summary != "Totals API" || !slices.Equal(d.Criteria, []string{"Net", "Gross"}) {
		t.Errorf("edited to %q %q", d.Summary, d.Criteria)
	}
}

func TestNothingIsCreatedBeforeApproval(t *testing.T) {
	tr := openTracker(t)
	ds := Arrive(three(), ApprovalHuman)
	if err := Approve(&ds[0]); err != nil {
		t.Fatal(err)
	}
	_, err := Create(context.Background(), tr, target, ds)
	if !errors.Is(err, ErrUndecided) || !strings.Contains(err.Error(), "D2") || !strings.Contains(err.Error(), "D3") {
		t.Fatalf("err = %v, want ErrUndecided naming D2 and D3", err)
	}
	if _, err := tr.Get(context.Background(), "BILL-1"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("a ticket was created before approval: %v", err)
	}
}

// createDroppingD3 approves D1 and D2, drops D3 and creates them, returning
// the drafts after creation and each one's ticket key.
func createDroppingD3(t *testing.T, tr *filetracker.Tracker) ([]Draft, map[string]string) {
	t.Helper()
	ds := Arrive(three(), ApprovalHuman)
	err := errors.Join(Approve(&ds[0]), Approve(&ds[1]), Drop(&ds[2]))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Create(context.Background(), tr, target, ds)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	keys := map[string]string{}
	for _, d := range got {
		keys[d.ID] = d.Ticket
	}
	return got, keys
}

func TestCreateWithADroppedDraftCreatesTheRest(t *testing.T) {
	got, keys := createDroppingD3(t, openTracker(t))
	if keys["D1"] == "" || keys["D2"] == "" || keys["D3"] != "" {
		t.Fatalf("tickets %v, want D1 and D2 created and D3 not", keys)
	}
	if got[0].State != StateCreated || got[1].State != StateCreated || got[2].State != StateDropped {
		t.Errorf("states %q %q %q", got[0].State, got[1].State, got[2].State)
	}
}

// The epic's ready tickets are exactly the two, D2 blocked by D1, as afm
// plan --project BILL-1 reads them.
func TestCreatedTicketsAreReadyToPlan(t *testing.T) {
	ctx := context.Background()
	tr := openTracker(t)
	_, keys := createDroppingD3(t, tr)
	set, err := tr.ListReady(ctx, tracker.Query{Project: "BILL-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 1 || set.Ready[0].Key != keys["D1"] {
		t.Errorf("ready %+v, want only %s", set.Ready, keys["D1"])
	}
	if len(set.Blocked) != 1 || set.Blocked[0].Key != keys["D2"] || !slices.Equal(set.Blocked[0].By, []string{keys["D1"]}) {
		t.Errorf("blocked %+v, want %s blocked by %s", set.Blocked, keys["D2"], keys["D1"])
	}
	if len(set.Held) != 0 {
		t.Errorf("held %+v, want none", set.Held)
	}
}

// Each ticket carries its clause ids, and its criteria are findable.
func TestCreatedTicketsCarryCriteriaAndClauses(t *testing.T) {
	tr := openTracker(t)
	got, keys := createDroppingD3(t, tr)
	ds := three()
	tk, err := tr.Get(context.Background(), keys["D2"])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ClauseIDs(tk.Description), ds[1].Clauses) {
		t.Errorf("clauses on %s: %q, want %q", tk.Key, ClauseIDs(tk.Description), ds[1].Clauses)
	}
	if !tracker.HasCriteria(tk.Description) || !strings.Contains(tracker.Criteria(tk.Description), "The page shows the totals") {
		t.Errorf("criteria on %s not findable:\n%s", tk.Key, tk.Description)
	}
	ledger := Keys(got)
	if !slices.Equal(ledger["prd-billing@v1.3#4.2.2.s1"], []string{keys["D2"]}) || len(ledger["prd-billing@v1.3#4.3.s1"]) != 0 {
		t.Errorf("clause keys %v", ledger)
	}
}

func TestCreateIsRepeatable(t *testing.T) {
	ctx := context.Background()
	tr := openTracker(t)
	ds := Arrive(three(), ApprovalAuto)
	first, err := Create(ctx, tr, target, ds)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Create(ctx, tr, target, first)
	if err != nil {
		t.Fatal(err)
	}
	for i := range first {
		if again[i].Ticket != first[i].Ticket {
			t.Errorf("%s created twice: %s then %s", first[i].ID, first[i].Ticket, again[i].Ticket)
		}
	}
	if _, err := tr.Get(ctx, "BILL-4"); !errors.Is(err, tracker.ErrNotFound) {
		t.Errorf("a fourth ticket exists: %v", err)
	}
}

// dropsCriteria is a tracker that keeps a ticket but loses the criteria
// heading from its description, as a tracker with a different format can.
type dropsCriteria struct{ *filetracker.Tracker }

func (d dropsCriteria) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	nt.Description = strings.ReplaceAll(nt.Description, "## Acceptance criteria", "Criteria")
	return d.Tracker.Create(ctx, nt) //nolint:wrapcheck // a test double
}

func TestReadBackWithNoCriteriaIsReported(t *testing.T) {
	ds := Arrive(three()[:1], ApprovalAuto)
	got, err := Create(context.Background(), dropsCriteria{openTracker(t)}, target, ds)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	d := got[0]
	if d.State != StateHeld || d.Ticket == "" || !strings.Contains(d.Problem, "criteria") {
		t.Fatalf("draft %+v, want held with its key and a problem naming the criteria", d)
	}
	if held := Held(got); len(held) != 1 || held[0].ID != "D1" {
		t.Errorf("Held = %+v, want D1", held)
	}
}

func TestReadBackWithoutClausesIsReported(t *testing.T) {
	tr := losesClauses{openTracker(t)}
	got, err := Create(context.Background(), tr, target, Arrive(three()[:1], ApprovalAuto))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].State != StateHeld || !strings.Contains(got[0].Problem, "clause") {
		t.Errorf("draft %+v, want held naming the clauses", got[0])
	}
}

type losesClauses struct{ *filetracker.Tracker }

func (l losesClauses) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	nt.Description, _, _ = strings.Cut(nt.Description, "## Requirements")
	return l.Tracker.Create(ctx, nt) //nolint:wrapcheck // a test double
}

func TestCreateRefuses(t *testing.T) {
	tests := []struct {
		name   string
		change func([]Draft)
		want   string
	}{
		{"nothing approved", func(ds []Draft) {
			for i := range ds {
				ds[i].State = StateDropped
			}
		}, "no draft is approved"},
		{"depends on a dropped draft", func(ds []Draft) { ds[0].State = StateDropped }, "D2 depends on D1, which was dropped; edit D2 with --not-depends-on D1, or drop it"},
		{"a cycle", func(ds []Draft) { ds[0].DependsOn = []string{"D2"} }, "cycle"},
		{"an unknown dependency", func(ds []Draft) { ds[2].DependsOn = []string{"D9"} }, "D9"},
		{"no project", nil, "project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := Arrive(three(), ApprovalAuto)
			tg := target
			if tt.change != nil {
				tt.change(ds)
			} else {
				tg.Project = ""
			}
			tr := openTracker(t)
			_, err := Create(context.Background(), tr, tg, ds)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one naming %q", err, tt.want)
			}
			if _, err := tr.Get(context.Background(), "BILL-1"); !errors.Is(err, tracker.ErrNotFound) {
				t.Errorf("a ticket was created: %v", err)
			}
		})
	}
}

func TestDependencyOnATrackerKeyIsLinked(t *testing.T) {
	ctx := context.Background()
	tr := openTracker(t)
	old, err := tr.Create(ctx, tracker.NewTicket{Project: "BILL-1", Status: "Done", Title: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	ds := Arrive(three()[:1], ApprovalAuto)
	ds[0].DependsOn = []string{old.Key}
	got, err := Create(ctx, tr, target, ds)
	if err != nil {
		t.Fatal(err)
	}
	set, err := tr.ListReady(ctx, tracker.Query{Project: "BILL-1", State: "Todo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Ready) != 1 || set.Ready[0].Key != got[0].Ticket {
		t.Errorf("ready %+v, want %s (its blocker is done)", set, got[0].Ticket)
	}
}

// failsSecond creates one ticket and then fails.
type failsSecond struct {
	*filetracker.Tracker
	n int
}

func (f *failsSecond) Create(ctx context.Context, nt tracker.NewTicket) (tracker.Ticket, error) {
	f.n++
	if f.n == 2 {
		return tracker.Ticket{}, errors.New("tracker down")
	}
	return f.Tracker.Create(ctx, nt) //nolint:wrapcheck // a test double
}

func TestCreateFailureKeepsWhatWasCreated(t *testing.T) {
	tr := &failsSecond{Tracker: openTracker(t)}
	got, err := Create(context.Background(), tr, target, Arrive(three(), ApprovalAuto))
	if err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("err = %v, want the tracker's", err)
	}
	if len(got) != 3 || got[0].Ticket == "" || got[0].State != StateCreated || got[1].Ticket != "" {
		t.Fatalf("got %+v, want D1 created and the rest not", got)
	}
	again, err := Create(context.Background(), tr, target, got)
	if err != nil {
		t.Fatal(err)
	}
	if again[0].Ticket != got[0].Ticket || again[1].Ticket == "" || again[2].Ticket == "" {
		t.Errorf("retry %+v, want D1 kept and the rest created", again)
	}
}

func TestBodyShape(t *testing.T) {
	d := three()[1]
	body := Body(d)
	for _, want := range []string{"## Acceptance criteria\n\n* The page shows the totals", "## Requirements", "* prd-billing@v1.3#4.2.1.s2", "Repo: web", "Size: S"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if tracker.Criteria(body) != "* The page shows the totals" {
		t.Errorf("criteria read as %q", tracker.Criteria(body))
	}
}

// A draft's description sits beside its Repo and Size lines, and each
// dependency with its reason under Depends on; the criteria and every
// clause id are still found.
func TestBodyCarriesTheDescriptionAndDependencyReasons(t *testing.T) {
	d := three()[1]
	d.Description = "## Story\n\nAs a buyer, I want totals, so that I know what I pay.\n\n## Scope\n\n* The page only\n"
	d.Reasons = map[string]string{"D1": "the totals endpoint"}
	body := Body(d)
	want := "Repo: web\nSize: S\n\n## Story\n\nAs a buyer, I want totals, so that I know what I pay.\n\n## Scope\n\n* The page only\n\n" +
		"## Depends on\n\n* D1: the totals endpoint\n\n## Acceptance criteria\n\n* The page shows the totals\n"
	if !strings.HasPrefix(body, want) {
		t.Errorf("body =\n%s\nwant it to start\n%s", body, want)
	}
	if tracker.Criteria(body) != "* The page shows the totals" || !slices.Equal(ClauseIDs(body), d.Clauses) {
		t.Errorf("criteria %q, clauses %q", tracker.Criteria(body), ClauseIDs(body))
	}
}

// A draft with no description or reasons gets the body it always did.
func TestBodyWithoutADescription(t *testing.T) {
	body := Body(three()[0])
	want := "Repo: api\nSize: M\n\n## Acceptance criteria\n\n* Totals are net, tax and gross\n\n## Requirements\n\n* prd-billing@v1.3#4.2.1.s1\n"
	if body != want {
		t.Errorf("body =\n%s\nwant\n%s", body, want)
	}
}

// The created ticket names each dependency by its tracker key, with the
// reason drafting gave.
func TestCreatedTicketNamesDependenciesByKey(t *testing.T) {
	ctx := context.Background()
	tr := openTracker(t)
	ds := Arrive(three(), ApprovalAuto)
	ds[1].Description = "As a buyer, I want totals."
	ds[1].Reasons = map[string]string{"D1": "the totals endpoint"}
	got, err := Create(ctx, tr, target, ds)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := tr.Get(ctx, got[1].Ticket)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"As a buyer, I want totals.", "* " + got[0].Ticket + ": the totals endpoint"} {
		if !strings.Contains(tk.Description, want) {
			t.Errorf("ticket lacks %q:\n%s", want, tk.Description)
		}
	}
	if got[1].State != StateCreated {
		t.Errorf("state %s, problem %q", got[1].State, got[1].Problem)
	}
}

// A description naming its own Requirements does not hide the clause ids
// afm writes.
func TestClauseIDsReadEveryRequirementsSection(t *testing.T) {
	d := three()[0]
	d.Description = "## Requirements\n\n* see the PRD\n"
	if got := ClauseIDs(Body(d)); !slices.Contains(got, d.Clauses[0]) {
		t.Errorf("clauses %q, want %s among them", got, d.Clauses[0])
	}
}

func TestEditDescription(t *testing.T) {
	blank, text := "  ", " ## Story\n\nAs a buyer.\n "
	tests := []struct {
		name string
		desc *string
		want string
	}{
		{"kept when not given", nil, "old"},
		{"replaced", &text, "## Story\n\nAs a buyer."},
		{"cleared", &blank, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := three()[0]
			d.Description, d.State = "old", StateApproved
			if err := Edit(&d, "Totals", []string{"Net"}, tt.desc); err != nil {
				t.Fatal(err)
			}
			if d.Description != tt.want || d.State != StateDraft {
				t.Errorf("description %q state %s, want %q and waiting", d.Description, d.State, tt.want)
			}
		})
	}
}

func TestUnlinkRemovesOnlyTheNamedDependencies(t *testing.T) {
	start := func() Draft {
		return Draft{ID: "D9", DependsOn: []string{"D1", "D2", "D3"}, Reasons: map[string]string{"D1": "reads it", "D2": "calls it"}}
	}
	d := start()
	if err := Unlink(&d, []string{"D2"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.DependsOn, []string{"D1", "D3"}) || len(d.Reasons) != 1 || d.Reasons["D1"] != "reads it" {
		t.Errorf("after Unlink D2: depends on %q for %v", d.DependsOn, d.Reasons)
	}
	d = start()
	if err := Unlink(&d, []string{"D1", "D7"}); !errors.Is(err, ErrBadEdit) || !strings.Contains(err.Error(), "D7") {
		t.Errorf("Unlink a draft it does not depend on: %v, want ErrBadEdit naming D7", err)
	}
	if len(d.DependsOn) != 3 || len(d.Reasons) != 2 {
		t.Errorf("a refused Unlink changed the draft: %q %v", d.DependsOn, d.Reasons)
	}
	d.Ticket = "BILL-1"
	d.State = StateCreated
	if err := Unlink(&d, []string{"D1"}); !errors.Is(err, ErrInTracker) {
		t.Errorf("Unlink a created ticket: %v, want ErrInTracker", err)
	}
}
