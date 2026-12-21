package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// homeRun creates a run of epic in o/r in state, with an unapproved plan of
// keys, each naming project as its epic in the tracker ("" for none), and
// each ticket saved in the state states gives it.
func homeRun(t *testing.T, st *store.Store, epic, state, project string, states map[string]string, keys ...string) store.Run {
	t.Helper()
	ctx := context.Background()
	r, err := st.CreateRun(ctx, store.Run{Epic: epic, StartedBy: "n", State: state, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	var ts []plan.Ticket
	for _, k := range keys {
		ts = append(ts, plan.Ticket{Key: k, Project: project})
	}
	body, err := json.Marshal(plan.Derive(nil, ts, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlan(ctx, r.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if s, ok := states[k]; ok {
			if err := st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: k, State: s}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return r
}

func home(t *testing.T, b *backend) api.Home {
	t.Helper()
	h, err := b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// A plan nobody approved is no build: its card reads plan waiting for
// approval while the newest plan waits, and once a run of it finished the
// card says what that run did, though the older plan's run is still planned.
func TestHomeAnUnapprovedPlanIsNotBuilding(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	homeRun(t, f.st, "Shop", store.RunPlanned, "", nil, "DEV-40")
	newer := homeRun(t, f.st, "Shop", store.RunPlanned, "", nil, "DEV-40")

	c := homeCard(t, home(t, f.b), "Shop")
	if c.Stage != api.EpicPlanWaiting || c.Outcome != "" {
		t.Errorf("card = %q (%q); want %q", c.Stage, c.Outcome, api.EpicPlanWaiting)
	}
	if got := needKinds(c.NeedsMe); !slices.Equal(got, []string{"plan:"}) || c.NeedsMe.Items[0].Run != newer.ID {
		t.Errorf("needs me = %+v; want the newer plan only", c.NeedsMe)
	}

	if err := f.st.SetRunState(ctx, newer.ID, store.RunFinished); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: newer.ID, Key: "DEV-40", State: scheduler.StateDone}); err != nil {
		t.Fatal(err)
	}
	c = homeCard(t, home(t, f.b), "Shop")
	if c.Stage != api.EpicNoRun || c.Outcome != "1 of 1 merged" || c.NeedsMe.Count != 0 {
		t.Errorf("card = %q (%q), needs %d; want no run going, 1 of 1 merged, nothing needed", c.Stage, c.Outcome, c.NeedsMe.Count)
	}

	if c := homeCard(t, home(t, f.b), fixtureEpic); c.Stage != api.EpicBuilding {
		t.Errorf("%s = %q; want building, its run runs", fixtureEpic, c.Stage)
	}
}

// A plan being made, as afm plan makes one for an epic nobody follows,
// reads planning on Home, not building, until it is recorded.
func TestHomeAPlanBeingMadeReadsPlanning(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	if _, err := f.st.CreateRun(context.Background(), store.Run{Epic: "Shop", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	if c := homeCard(t, home(t, f.b), "Shop"); c.Stage != api.EpicPlanning {
		t.Errorf("card = %q (%q); want planning", c.Stage, c.Outcome)
	}
}

// A plan older than the server's plan age waits no more, and a server can
// set its own age.
func TestHomePlanAgeIsSetPerServer(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	homeRun(t, f.st, "Shop", store.RunPlanned, "", nil, "DEV-40")
	f.b.cfg.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }

	if c := homeCard(t, home(t, f.b), "Shop"); c.Stage != api.EpicNoRun || c.Outcome != "no tickets built" {
		t.Errorf("card = %q (%q); want no run going, no tickets built: the plan is past 7 days", c.Stage, c.Outcome)
	}
	f.b.cfg.PlanAge = 30 * 24 * time.Hour
	if c := homeCard(t, home(t, f.b), "Shop"); c.Stage != api.EpicPlanWaiting {
		t.Errorf("card = %q; want plan waiting, the server's age is 30 days", c.Stage)
	}
}

// Runs started with a ticket key as their project show under the epic
// their tickets name in the tracker, one card counting both; a run whose
// tickets name none shows under its own project.
func TestHomeGroupsRunsUnderTheirTicketsEpic(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	a := homeRun(t, f.st, "XY-3770", store.RunFinished, "XY-3000", map[string]string{"XY-3770": scheduler.StateDone}, "XY-3770")
	b := homeRun(t, f.st, "XY-3771", store.RunFinished, "XY-3000", map[string]string{"XY-3771": scheduler.StateHeld}, "XY-3771")
	homeRun(t, f.st, "Loose", store.RunFinished, "", map[string]string{"DEV-50": scheduler.StateDone}, "DEV-50")

	h := home(t, f.b)
	for _, gone := range []string{"XY-3770", "XY-3771"} {
		if slices.ContainsFunc(h.Epics, func(e api.HomeEpic) bool { return e.Epic == gone }) {
			t.Errorf("Home has a card for %s; want its run under XY-3000", gone)
		}
	}
	c := homeCard(t, h, "XY-3000")
	if !slices.Equal(c.Runs, []int64{b.ID, a.ID}) || c.Stage != api.EpicNoRun || c.Outcome != "1 merged, 1 held" {
		t.Errorf("XY-3000 = runs %v, %q (%q); want both runs, no run going, 1 merged, 1 held", c.Runs, c.Stage, c.Outcome)
	}
	if got := needKinds(c.NeedsMe); !slices.Equal(got, []string{"held:XY-3771"}) {
		t.Errorf("needs me = %q; want the held ticket", got)
	}
	if c := homeCard(t, h, "Loose"); c.Outcome != "1 of 1 merged" {
		t.Errorf("Loose = %q; want 1 of 1 merged", c.Outcome)
	}
}

// What a card with no run going says its runs did, from each ticket's
// state in its newest run.
func TestRunsOutcome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		states []string
		want   string
	}{
		{[]string{"done", "done", "done", "done"}, "4 of 4 merged"},
		{[]string{"held"}, "1 held"},
		{[]string{"done", "stalled", "done"}, "2 merged, 1 stopped"},
		{[]string{"review", "done", "closed", "interrupted"}, "1 merged, 1 waits to merge, 2 stopped"},
		{[]string{"queued", "resumed", "held"}, "1 held, 2 not built"},
		{nil, "no tickets built"},
	}
	for _, tt := range tests {
		if got := runsOutcome(tt.states); got != tt.want {
			t.Errorf("runsOutcome(%q) = %q; want %q", tt.states, got, tt.want)
		}
	}
}

// A later plan holding any of a plan's tickets replaces it, whatever
// project the later run was started with.
func TestAPlanOfTheSameTicketsSupersedesIt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	old := homeRun(t, f.st, "XY-3770", store.RunPlanned, "XY-3000", nil, "XY-3770")
	later := homeRun(t, f.st, "XY-3000", store.RunPlanned, "XY-3000", nil, "XY-3770", "XY-3771")
	checkSuperseded(t, f.b, old.ID, "replaced by run "+itoa(later.ID)+"'s plan")
	v, err := f.b.RunPlan(context.Background(), api.RunRef(later.ID))
	if err != nil || v.State != api.PlanWaiting {
		t.Errorf("later plan = %q, %v; want waiting", v.State, err)
	}
}

// A person dismisses a waiting plan from its page: it is superseded, kept
// with who dismissed it and why, and its card no longer waits on it.
func TestDismissPlanSupersedesIt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := homeRun(t, f.st, "Shop", store.RunPlanned, "", nil, "DEV-40")

	v, err := f.b.DismissPlan(ctx, api.RunRef(r.ID), "naresh", "made by mistake")
	if err != nil {
		t.Fatal(err)
	}
	why := "dismissed by naresh: made by mistake"
	if v.State != api.PlanSuperseded || v.Superseded != why {
		t.Errorf("plan = %q (%q); want superseded, %q", v.State, v.Superseded, why)
	}
	checkNoticedOnce(t, f.b, r.ID)
	if c := homeCard(t, home(t, f.b), "Shop"); c.Stage != api.EpicNoRun || c.NeedsMe.Count != 0 {
		t.Errorf("card = %q, needs %d; want no run going, nothing needed", c.Stage, c.NeedsMe.Count)
	}
	if _, err := f.b.DismissPlan(ctx, api.RunRef(r.ID), "naresh", ""); !errors.Is(err, api.ErrConflict) {
		t.Errorf("dismissing again = %v; want a conflict", err)
	}
	if err := f.b.supersede(ctx, r); err != nil {
		t.Fatal(err)
	}
	checkNoticedOnce(t, f.b, r.ID)
}

// epicTracker reports each ticket's epic as keyed reads find it, counting
// its reads; it fails while fail is set.
type epicTracker struct {
	epics map[string]string
	fail  error
	reads int
}

func (e *epicTracker) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	e.reads++
	if e.fail != nil {
		return tracker.ReadySet{}, e.fail
	}
	var set tracker.ReadySet
	for _, k := range q.Keys {
		if epic, ok := e.epics[k]; ok {
			set.LeftOut = append(set.LeftOut, tracker.Held{Ticket: tracker.Ticket{Key: k, Project: epic, Status: "Done"}, Reason: "done"})
		}
	}
	return set, nil
}

// A run planned before plans named a ticket's epic, started with the
// ticket's key or with no project, shows under the epic the tracker says
// its tickets are in, read once and kept; a run whose tickets the tracker
// puts in no epic keeps its own card.
func TestHomeFindsOlderRunsEpicInTheTracker(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	tr := &epicTracker{epics: map[string]string{"XY-3772": "XY-3661", "XY-4120": "XY-3661", "XY-5": ""}}
	f.b.cfg.Ready = func(pack.Pack) (readyLister, error) { return tr, nil }
	f.b.statuses.wait = waitLimit
	a := homeRun(t, f.st, "XY-3772", store.RunFinished, "", map[string]string{"XY-3772": scheduler.StateDone}, "XY-3772")
	b := homeRun(t, f.st, "", store.RunFinished, "", map[string]string{"XY-4120": scheduler.StateDone}, "XY-4120")
	homeRun(t, f.st, "XY-5", store.RunFinished, "", map[string]string{"XY-5": scheduler.StateDone}, "XY-5")
	// The tracker cannot read XY-9, so it is never saved and asked about
	// at every load, beside the epics already saved.
	homeRun(t, f.st, "XY-9", store.RunFinished, "", map[string]string{"XY-9": scheduler.StateDone}, "XY-9")

	check := func(when string) {
		t.Helper()
		h := home(t, f.b)
		if slices.ContainsFunc(h.Epics, func(e api.HomeEpic) bool { return e.Epic == "XY-3772" || e.Epic == "" }) {
			t.Errorf("%s: Home has a card for XY-3772 or for no epic; want both runs under XY-3661", when)
		}
		if c := homeCard(t, h, "XY-3661"); !slices.Equal(c.Runs, []int64{b.ID, a.ID}) || c.Outcome != "2 of 2 merged" {
			t.Errorf("%s: XY-3661 = runs %v (%q); want both runs, 2 of 2 merged", when, c.Runs, c.Outcome)
		}
		homeCard(t, h, "XY-5")
		homeCard(t, h, "XY-9")
	}
	check("first load")
	reads := tr.reads
	check("with XY-9 still unread")
	if tr.reads != reads+1 {
		t.Errorf("tracker read %d more times; want once, for XY-9 alone", tr.reads-reads)
	}
	tr.fail = errors.New("tracker down")
	check("tracker down")
}

// A ticket held in one run and merged in a later one counts as merged:
// only its latest attempt counts, whichever card that run shows under.
func TestHomeCountsOnlyATicketsLatestAttempt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	homeRun(t, f.st, "XY-3770", store.RunFinished, "", map[string]string{"XY-3770": scheduler.StateDone, "XY-3771": scheduler.StateHeld}, "XY-3770", "XY-3771")
	homeRun(t, f.st, "Other", store.RunFinished, "", map[string]string{"XY-3771": scheduler.StateDone}, "XY-3771")

	c := homeCard(t, home(t, f.b), "XY-3770")
	if c.Outcome != "2 of 2 merged" || c.NeedsMe.Count != 0 {
		t.Errorf("XY-3770 = %q, needs %+v; want 2 of 2 merged, nothing held", c.Outcome, c.NeedsMe)
	}
}
