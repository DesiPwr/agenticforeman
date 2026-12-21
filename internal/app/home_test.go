package app

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// homeCard is the card of epic on Home.
func homeCard(t *testing.T, h api.Home, epic string) api.HomeEpic {
	t.Helper()
	i := slices.IndexFunc(h.Epics, func(e api.HomeEpic) bool { return e.Epic == epic })
	if i < 0 {
		t.Fatalf("Home has no card for %s: %+v", epic, h.Epics)
	}
	return h.Epics[i]
}

// needKinds are the items' kinds and what each points at, in order.
func needKinds(n api.NeedsMe) []string {
	out := make([]string, len(n.Items))
	for i, it := range n.Items {
		out[i] = it.Kind + ":" + it.Ticket
	}
	return out
}

func sample(t *testing.T, st *store.Store, run int64, weekly float64) {
	t.Helper()
	body, err := json.Marshal(resources.Sample{RunID: run, Plan: &resources.PlanUsage{Weekly: weekly, Current: weekly}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent(context.Background(), store.Event{RunID: run, Kind: resources.EventSampled, Subject: "run", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
}

// wantLinks checks each item has what its link is built from: the run,
// decision, pull request and URL want names, and want's text when it has
// one.
func wantLinks(t *testing.T, got, want []api.NeedItem) {
	t.Helper()
	for i, w := range want {
		g := got[i]
		if g.Run != w.Run || g.Decision != w.Decision || g.PR != w.PR || g.URL != w.URL || w.Text != "" && g.Text != w.Text {
			t.Errorf("item %d = %+v; want %+v", i, g, w)
		}
	}
}

// needyRuns gives the fixture's epic what needs a person: an open question
// in its run, DEV-29 held there and again in a later planned run whose plan
// waits, DEV-30 sent back by QA, a person's own resume of DEV-28, and plan
// readings from 30% to 34% of the week. It returns the question and the
// later run.
func needyRuns(t *testing.T, f *backendFixture) (store.PersonDecision, store.Run) {
	t.Helper()
	ctx := context.Background()
	st := f.st
	if err := st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-29", State: scheduler.StateHeld, Waits: "an older hold"}); err != nil {
		t.Fatal(err)
	}
	q, err := st.FilePersonDecision(ctx, store.PersonDecision{RunID: f.run.ID, Asker: "architect", Question: "REST or gRPC?",
		Tickets: []string{"DEV-28"}, Options: []string{"REST", "gRPC"}, Recommended: 1, Reason: "simpler"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.Resume{
		{RunID: f.run.ID, TicketKey: "DEV-30", By: "Tess", Reason: "a tester moved it to QA Failed", Round: 1, PR: 9},
		{RunID: f.run.ID, TicketKey: "DEV-28", By: "naresh", Reason: "go on"},
	} {
		if _, err := st.RequestResume(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	sample(t, st, f.run.ID, 0.30)
	sample(t, st, f.run.ID, 0.34)
	later, err := st.CreateRun(ctx, store.Run{Epic: fixtureEpic, StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: later.ID, Key: "DEV-29", State: scheduler.StateHeld, Waits: "needs a product call"}); err != nil {
		t.Fatal(err)
	}
	savePlan(t, st, later)
	return q, later
}

// An epic known only from its runs gets a card whose needs-me lists each
// thing once, with what its link needs: the run's open question, the newer
// run's plan to approve, each ready pull request, a ticket held in two runs
// once (its newest), and a ticket QA sent back. A person's own resume is no
// bounce, and the other epic's run needs nothing.
func TestHomeListsWhatEachRunOnlyEpicNeeds(t *testing.T) {
	t.Parallel()
	f := mergeFixture(t)
	q, later := needyRuns(t, f)

	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	e := homeCard(t, h, fixtureEpic)
	// DEV-31 uses the api DEV-28 writes, so it is not ready to merge until
	// DEV-28 merges, as afm merge says too: it waits on no person.
	want := []string{"question:", "plan:", "merge:DEV-28", "held:DEV-29", "qa:DEV-30"}
	if got := needKinds(e.NeedsMe); !slices.Equal(got, want) || e.NeedsMe.Count != len(want) {
		t.Fatalf("needs me = %q, count %d; want %q, each once", got, e.NeedsMe.Count, want)
	}
	wantLinks(t, e.NeedsMe.Items, []api.NeedItem{
		{Decision: q.ID, Run: f.run.ID, Text: "REST or gRPC?"},
		{Run: later.ID},
		{Run: f.run.ID, PR: 8, URL: "u8"},
		{Run: later.ID, Text: "needs a product call"},
		{Run: f.run.ID, PR: 9},
	})
	if e.Followed || !slices.Equal(e.Runs, []int64{later.ID, f.run.ID}) || e.Stage != api.EpicBuilding {
		t.Errorf("card = %+v; want not followed, its runs newest first, building", e)
	}
	if !e.UsageKnown || e.Usage < 0.0399 || e.Usage > 0.0401 {
		t.Errorf("usage = %v (known %v); want the 4%% its run used", e.Usage, e.UsageKnown)
	}
	if old := homeCard(t, h, "Old"); old.NeedsMe.Count != 0 || old.UsageKnown {
		t.Errorf("Old = %+v; want nothing needed and no usage", old)
	}
}

// A followed epic's card carries its stage, PRD and what needs a person:
// review's question first, then its drafts to approve as one item counting
// each draft. The epic page has the same needs-me.
func TestHomeListsAFollowedEpicsQuestionsAndDrafts(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, `{"answered": [], "questions": [{"id": "Q1", "question": "Do carts expire?", "owner": "product",
		"options": ["yes", "no"], "recommended": 1, "clauses": ["shop@v1.0#1.s1"]}]}`)
	e := f.start(t)
	if len(e.Questions) != 1 {
		t.Fatalf("questions = %+v; want review's one", e.Questions)
	}
	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Epics) != 1 {
		t.Fatalf("Home = %+v; want one card", h.Epics)
	}
	c := h.Epics[0]
	if !c.Followed || c.Stage != api.EpicWaiting || c.Latest != "1.0" || c.ReadAt == nil || c.ActiveAt == nil {
		t.Errorf("card = %+v; want followed, waiting, v1.0 read", c)
	}
	if got := needKinds(c.NeedsMe); !slices.Equal(got, []string{"question:"}) || c.NeedsMe.Items[0].Decision != e.Questions[0].ID {
		t.Errorf("needs me = %+v; want review's question", c.NeedsMe)
	}
	if !slices.Equal(needKinds(e.NeedsMe), needKinds(c.NeedsMe)) {
		t.Errorf("epic page needs me = %+v; want Home's", e.NeedsMe)
	}

	g := newEpicFixture(t, noQuestions)
	g.start(t)
	h, err = g.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n := h.Epics[0].NeedsMe
	if got := needKinds(n); !slices.Equal(got, []string{"approve:"}) || n.Count != 2 || n.Items[0].Count != 2 {
		t.Errorf("needs me = %+v; want one approve item for both drafts", n)
	}
}

// The week's usage is the server's own reading, once it has one.
func TestHomeShowsTheWeeksUsage(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	if _, err := f.b.Home(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.b.planUsage.wait()
	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h.Week.Weekly != 0.38 || h.Week.Reading || h.Week.At == nil {
		t.Errorf("week = %+v; want the server's 38%% reading", h.Week)
	}
}

// While Linear is rate-limited, Home says until when, in the server's time,
// and says nothing once the limit ends.
func TestHomeSaysWhenLinearIsRateLimited(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h.TrackerLimit != "" {
		t.Errorf("TrackerLimit = %q with no limit, want none", h.TrackerLimit)
	}
	reset := time.Now().Add(90 * time.Minute)
	f.b.cfg.Linear.Limit(reset)
	h, err = f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := "Linear is rate-limited until " + reset.Local().Format("15:04"); h.TrackerLimit != want {
		t.Errorf("TrackerLimit = %q, want %q", h.TrackerLimit, want)
	}
	// Linear reports room before the reset: the end Home shows moves to then.
	room := time.Now().Add(time.Minute)
	f.b.cfg.Linear.Room(room)
	h, err = f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := "Linear is rate-limited until " + room.Local().Format("15:04"); h.TrackerLimit != want {
		t.Errorf("TrackerLimit after room = %q, want the earlier end %q", h.TrackerLimit, want)
	}
}

// Cards go newest activity first; a tie goes by key.
func TestHomeOrdersByNewestActivity(t *testing.T) {
	t.Parallel()
	at := func(m int) *time.Time { v := time.Date(2026, 12, 3, 9, m, 0, 0, time.UTC); return &v }
	es := []api.HomeEpic{
		{EpicRow: api.EpicRow{Epic: "B"}, ActiveAt: at(1)},
		{EpicRow: api.EpicRow{Epic: "C"}},
		{EpicRow: api.EpicRow{Epic: "A"}, ActiveAt: at(5)},
		{EpicRow: api.EpicRow{Epic: "D"}, ActiveAt: at(1)},
	}
	sortHome(es)
	var got []string
	for _, e := range es {
		got = append(got, e.Epic)
	}
	if !slices.Equal(got, []string{"A", "B", "D", "C"}) {
		t.Errorf("order = %q", got)
	}
}
