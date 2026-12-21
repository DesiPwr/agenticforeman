package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A followed epic whose review asked a question says so on Home and its
// page alike: the person answers now, linked to the question, since review
// stopped, and drafting follows.
func TestHomeAndTheEpicSayNowAndNext(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, `{"answered": [], "questions": [{"id": "Q1", "question": "Do carts expire?", "owner": "product",
		"options": ["yes", "no"], "recommended": 1, "clauses": ["shop@v1.0#1.s1"]}]}`)
	e := f.start(t)
	c := homeCard(t, home(t, f.b), shopEpic)
	for where, a := range map[string]api.Activity{"home": c.Activity, "epic": e.Activity} {
		if a.Now.Who != api.WhoYou || a.Now.Text != "1 question from review waits for your answer" || a.Now.Since == nil {
			t.Errorf("%s now = %+v; want the question waiting on you, since review stopped", where, a.Now)
		}
		if a.Now.Link == nil || a.Now.Link.Decision != e.Questions[0].ID {
			t.Errorf("%s link = %+v; want review's question", where, a.Now.Link)
		}
		if a.Next.Who != api.WhoAFM || !strings.Contains(a.Next.Text, "drafter") {
			t.Errorf("%s next = %+v; want afm's drafter", where, a.Next)
		}
	}
}

// A plan being made says the architect plans it, since when, and that the
// person approves it next.
func TestHomeSaysTheArchitectIsPlanning(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	r, err := f.st.CreateRun(context.Background(), store.Run{Epic: "Shop", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	a := homeCard(t, home(t, f.b), "Shop").Activity
	if a.Now.Agent != "architect" || a.Now.Text != "afm's architect is planning the build" || a.Now.Since == nil || !a.Now.Since.Equal(r.StartedAt) {
		t.Errorf("now = %+v; want the architect planning since %v", a.Now, r.StartedAt)
	}
	if a.Next.Who != api.WhoYou || a.Next.Text != "you approve the plan here" {
		t.Errorf("next = %+v; want the person approving the plan", a.Next)
	}
}

// A failed read of the PRD shows on the card in plain words, when it
// happened, and when afm reads it again.
func TestAFailedPRDReadShowsWithItsRetry(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t, noQuestions)
	f.start(t)
	ctx := context.Background()
	fl, err := f.b.st.FollowByEpic(ctx, shopEpic)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.b.st.RecordFollowRead(ctx, fl.ID, store.FollowRead{Error: "fetch: Could not resolve host: github.com"}); err != nil {
		t.Fatal(err)
	}
	f.b.followEvery.Store(int64(time.Hour))
	p := homeCard(t, home(t, f.b), shopEpic).Activity.Problem
	if p == nil || !strings.Contains(p.Text, "Could not resolve host") || p.At == nil || p.RetryAt == nil {
		t.Fatalf("problem = %+v; want the failed read, when, and the retry", p)
	}
	if got := p.RetryAt.Sub(*p.At); got != time.Hour {
		t.Errorf("retry %v after the read; want an hour, the server's interval", got)
	}
	if !strings.HasPrefix(p.Then, "afm reads it again at ") {
		t.Errorf("then = %q; want when afm reads it again", p.Then)
	}
}

// While a run builds, its card names the tickets building and waiting,
// and its feed shows the latest steps across them, newest first.
func TestABuildingCardHasAFeed(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	r := homeRun(t, f.st, "Shop", store.RunRunning, "", map[string]string{
		"DEV-40": scheduler.StateBuilding, "DEV-41": scheduler.StateQueued}, "DEV-40", "DEV-41")
	for _, body := range []string{`{"ticket":"DEV-40","args":{"status":"progress","summary":"a"}}`, `{"ticket":"DEV-40","args":{"status":"done","summary":"b"}}`} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: r.ID, Kind: hub.EventReport, Subject: "DEV-40", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	a := homeCard(t, home(t, f.b), "Shop").Activity
	if !strings.HasPrefix(a.Now.Text, "afm's builders are building 1 ticket (DEV-40); 1 waits (DEV-41: ") {
		t.Errorf("now = %q; want DEV-40 building and DEV-41 waiting, with why", a.Now.Text)
	}
	if len(a.Feed) != 2 || a.Feed[0].Text != "Builder reported done" || a.Feed[0].Ticket != "DEV-40" || a.Feed[0].Run != r.ID {
		t.Errorf("feed = %+v; want DEV-40's two reports, newest first", a.Feed)
	}
}

// Home's pulse moves when a run's event lands and when a plan begins, and
// holds still otherwise.
func TestHomePulseMoves(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	pulse := func() string {
		t.Helper()
		p, err := f.b.HomePulse(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := pulse()
	if pulse() != first {
		t.Fatal("pulse moved with nothing changed")
	}
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: "k"}); err != nil {
		t.Fatal(err)
	}
	second := pulse()
	if second == first {
		t.Error("pulse held still after an event")
	}
	f.b.epicPlans.begin("Shop")
	if pulse() == second {
		t.Error("pulse held still when a plan began")
	}
}
