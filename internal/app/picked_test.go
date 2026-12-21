package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/tracker/filetracker"
)

const pickedCriteria = "Build it.\n\n## Acceptance criteria\n\n* It works\n"

// pickedTracker is a file tracker holding T-1 (Billing, ready), T-2 (Ops,
// another epic, ready), T-3 (Billing, already in progress) and T-4
// (Billing, ready, never picked).
func pickedTracker(t *testing.T) *filetracker.Tracker {
	t.Helper()
	tr, err := filetracker.New(t.TempDir(), filetracker.Config{Prefix: "T", Statuses: []string{"Todo", "In Progress", "Done"}, Done: []string{"Done"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, nt := range []tracker.NewTicket{
		{Project: "Billing", Status: "Todo", Title: "Invoice API", Description: pickedCriteria},
		{Project: "Ops", Status: "Todo", Title: "Totals page", Description: pickedCriteria},
		{Project: "Billing", Status: "In Progress", Title: "Already started", Description: pickedCriteria},
		{Project: "Billing", Status: "Todo", Title: "Not picked", Description: pickedCriteria},
	} {
		if _, err := tr.Create(ctx, nt); err != nil {
			t.Fatal(err)
		}
	}
	return tr
}

func TestMakePlanOfPickedTickets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOpts(t, t.TempDir())
	o.Team, o.Tickets = "T", []string{"T-1", "T-2", "T-3"}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes")}}
	var out bytes.Buffer

	r, p, err := makePlan(ctx, st, o, planNames{}, pickedTracker(t), rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if !slices.Equal(p.Order, []string{"T-1", "T-2"}) {
		t.Errorf("planned %v, want exactly the ready picked tickets T-1 and T-2", p.Order)
	}
	if e, _ := p.Ticket("T-2"); e.Project != "Ops" {
		t.Errorf("T-2's project = %q, want Ops, the other epic", e.Project)
	}
	if !slices.Equal(p.Picked, o.Tickets) {
		t.Errorf("picked = %v, want %v", p.Picked, o.Tickets)
	}
	if len(p.LeftOut) != 1 || p.LeftOut[0].Key != "T-3" || !strings.Contains(p.LeftOut[0].Reason, `"In Progress"`) {
		t.Errorf("left out = %+v, want T-3 as in progress", p.LeftOut)
	}
	for _, want := range []string{"Picked tickets: T-1, T-2, T-3", "Totals page (project Ops)", "Left out:", `T-3: it is in "In Progress", not "Todo"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plan lacks %q:\n%s", want, out.String())
		}
	}
	if r.Epic != "Billing" {
		t.Errorf("run epic = %q, want the project it is filed under", r.Epic)
	}
}

// A ticket held for no criteria is said to be left out too, with why.
// Pasted keys plan with no tracker project, as from a kept project whose
// pack has one per epic, and the plan waits for a person's approval.
func TestMakePlanOfPickedTicketsWithNoTrackerProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOpts(t, t.TempDir())
	o.Project, o.Team, o.Tickets = "", "T", []string{"T-1", "T-2"}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), relReply("consumes")}}
	r, p, err := makePlan(ctx, st, o, planNames{}, pickedTracker(t), rt, io.Discard)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if !slices.Equal(p.Order, []string{"T-1", "T-2"}) || p.TakesEpic {
		t.Errorf("planned %v, takes epic %v; want exactly T-1 and T-2", p.Order, p.TakesEpic)
	}
	saved, err := st.GetPlan(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != store.RunPlanned || saved.Approved() {
		t.Errorf("run %d is %s, plan approved %v; want it waiting for a person", r.ID, r.State, saved.Approved())
	}
}

func TestMakePlanOfPickedTicketsSaysWhyAHeldOneIsLeftOut(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	tr := &fakeLister{set: tracker.ReadySet{
		Ready: []tracker.Ticket{{Key: "T-1", Project: "Billing"}},
		Held:  []tracker.Held{{Ticket: tracker.Ticket{Key: "T-9"}, Reason: tracker.ReasonNoCriteria}},
	}}
	o := planOpts(t, t.TempDir())
	o.Tickets = []string{"T-1", "T-9"}
	_, p, err := makePlan(context.Background(), st, o, planNames{}, tr, &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tr.q.Keys, o.Tickets) {
		t.Errorf("asked the tracker for %v, want %v", tr.q.Keys, o.Tickets)
	}
	if len(p.LeftOut) != 1 || p.LeftOut[0] != (plan.HeldTicket{Key: "T-9", Reason: tracker.ReasonNoCriteria}) {
		t.Errorf("left out = %+v, want T-9 for no criteria", p.LeftOut)
	}
}

func TestMakePlanRefusesWhenNoPickedTicketCanBePlanned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	o := planOpts(t, t.TempDir())
	o.Team, o.Tickets = "T", []string{"T-3", "T-404"}
	_, _, err := makePlan(ctx, st, o, planNames{}, pickedTracker(t), mustNotRun{t}, &bytes.Buffer{})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "T-3") || !strings.Contains(err.Error(), "T-404: "+tracker.ReasonUnreadable) {
		t.Fatalf("err = %v, want a refusal naming each ticket and why", err)
	}
	if _, err := st.LatestPlannedRun(ctx, "Billing", "o/r"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a planned run was left behind: %v", err)
	}
}

func TestRunQueryListsAPlansPickedTickets(t *testing.T) {
	t.Parallel()
	o := cli.RunOptions{Project: "Billing", Team: "T", ReadyState: "Todo"}
	if q := runQuery(o, plan.Plan{}); q.Keyed() || q.Project != "Billing" {
		t.Errorf("a project's plan lists %+v, want the project", q)
	}
	q := runQuery(o, plan.Plan{Picked: []string{"T-1", "T-2"}})
	if !slices.Equal(q.Keys, []string{"T-1", "T-2"}) || q.State != "Todo" {
		t.Errorf("a picked plan lists %+v, want exactly T-1 and T-2", q)
	}
}

// savedPickedPlan stores an approved Billing plan of the picked tickets.
func savedPickedPlan(t *testing.T, st *store.Store, picked ...string) store.Run {
	t.Helper()
	ctx := context.Background()
	r, _ := st.CreateRun(ctx, store.Run{Epic: "Billing", State: store.RunPlanned, Repo: "o/r"})
	body := `{"order": ["` + picked[0] + `"], "picked": ["` + strings.Join(picked, `", "`) + `"]}`
	if err := st.SavePlan(ctx, r.ID, body); err != nil {
		t.Fatal(err)
	}
	if err := st.ApprovePlan(ctx, r.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApprovedRunBuildsAPickedPlanWhenAskedForThoseTickets(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	want := savedPickedPlan(t, st, "T-1", "T-2")
	o := billingRun
	o.Tickets = []string{"T-2", "T-1"}
	r, p, err := approvedRun(context.Background(), st, o, "n", mustNotPlan(t))
	if err != nil || r.ID != want.ID || !slices.Equal(p.Picked, []string{"T-1", "T-2"}) {
		t.Fatalf("run %+v, plan %+v, %v; want run %d", r, p, err, want.ID)
	}
}

func TestApprovedRunRefusesAPlanOfOtherTickets(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	savedPickedPlan(t, st, "T-1")
	o := billingRun
	o.Tickets = []string{"T-2"}
	_, _, err := approvedRun(context.Background(), st, o, "n", mustNotPlan(t))
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "--ticket T-2") {
		t.Errorf("err = %v, want a refusal saying how to plan T-2", err)
	}
}

func TestAutoApprovePlansThePickedTicketsAgain(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	savedPlan(t, st, true) // the whole project's
	o := autoRun()
	o.Tickets = []string{"T-2"}
	planned := false
	_, _, err := approvedRun(context.Background(), st, o, "n", func(context.Context) (store.Run, error) {
		planned = true
		return savedPickedPlan(t, st, "T-2"), nil
	})
	if err != nil || !planned {
		t.Errorf("planned %v, err %v; want a new plan of T-2", planned, err)
	}
}

func TestPlanViewShowsPickedTicketsTheirProjectAndThoseLeftOut(t *testing.T) {
	t.Parallel()
	p := plan.Derive(nil, []plan.Ticket{{Key: "T-2", Project: "Ops"}}, nil)
	p.Picked = []string{"T-2", "T-3"}
	p.LeftOut = []plan.HeldTicket{{Key: "T-3", Reason: "in progress"}}
	v := planView(p, nil)
	if len(v.Tickets) != 1 || v.Tickets[0].Project != "Ops" {
		t.Errorf("tickets = %+v, want T-2 in Ops", v.Tickets)
	}
	if !slices.Equal(v.Picked, p.Picked) || len(v.LeftOut) != 1 || v.LeftOut[0] != (api.HeldTicket{Ticket: "T-3", Reason: "in progress"}) {
		t.Errorf("picked %v, left out %+v", v.Picked, v.LeftOut)
	}
}

// The New run form lists a project's ready tickets, of its own tracker
// project or of another epic, in the pack's ready status.
func TestBackendListsAProjectsReadyTickets(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	withPacks(f)
	var asked pack.Pack
	f.b.cfg.Ready = func(p pack.Pack) (readyLister, error) {
		asked = p
		return pickedTracker(t), nil
	}
	ctx := context.Background()
	proj := checked(t, api.Project{Name: "afm", Options: api.RunOptions{Project: "Billing", Team: "T", ReadyState: "Todo",
		GitHubRepo: "o/r", Repo: "/r", Checks: []string{"make test"}}})
	if _, err := f.b.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	list, err := f.b.ReadyTickets(ctx, "afm", "")
	if err != nil {
		t.Fatalf("ReadyTickets: %v", err)
	}
	var keys []string
	for _, r := range list.Ready {
		keys = append(keys, r.Key+" "+r.Title)
	}
	if list.Project != "Billing" || !slices.Equal(keys, []string{"T-1 Invoice API", "T-4 Not picked"}) {
		t.Errorf("listed %q: %v; want Billing's ready T-1 and T-4", list.Project, keys)
	}
	if asked.Dir != f.b.cfg.Pack.Dir {
		t.Errorf("opened the tracker of pack %q, want the server's", asked.Dir)
	}
	if list, err = f.b.ReadyTickets(ctx, "afm", "Ops"); err != nil || len(list.Ready) != 1 || list.Ready[0].Key != "T-2" {
		t.Errorf("Ops lists %+v, %v; want T-2", list, err)
	}
	if _, err := f.b.ReadyTickets(ctx, "nope", ""); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("an unknown project: %v, want not found", err)
	}
}

// mustNotRun is an architect runtime that fails the test if asked anything.
type mustNotRun struct{ t *testing.T }

func (m mustNotRun) Start(context.Context, runtime.Request) (runtime.Result, error) {
	m.t.Error("the architect was asked to plan")
	return runtime.Result{}, errors.New("must not run")
}
