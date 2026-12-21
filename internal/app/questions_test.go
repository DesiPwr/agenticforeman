package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A question afm raises shows in the inbox as a question with its ticket.
func TestInboxShowsARaisedBuilderQuestionWithItsTicket(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	body := "DEV-28 asked the architect (message 21) and it had no answer from the architect in 5m0s, so afm raises it to you. The question: Which table?"
	if _, err := f.st.SendMessage(ctx, store.Message{RunID: f.run.ID, From: hub.BuilderName("DEV-28"), To: hub.Operator, Kind: store.KindQuestion, Body: body}); err != nil {
		t.Fatal(err)
	}
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(items, func(it api.InboxItem) bool {
		return it.Kind == "question" && it.Ticket == "DEV-28" && strings.Contains(it.Text, "Which table?")
	}) {
		t.Errorf("inbox = %+v, want the raised question with its ticket", items)
	}
}

// The ticket page shows a builder's questions to the architect and how
// each was settled, saying who did each.
func TestBackendTicketTimelineShowsBuilderQuestionsAndAnswers(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	for _, e := range []store.Event{
		{Kind: hub.EventBuilderQuestion, Body: `{"agent":"builder-DEV-28","ticket":"DEV-28","message":21,"kind":"blocking","question":"Which table holds invoices?"}`},
		{Kind: hub.EventQuestionAnswered, Body: `{"agent":"builder-DEV-28","ticket":"DEV-28","message":21,"answer":"The invoices table."}`},
		{Kind: hub.EventQuestionPassed, Body: `{"agent":"builder-DEV-28","ticket":"DEV-28","message":24,"answer":"passed to the person as decision 3: a scope call","decision_id":3}`},
		{Kind: hub.EventQuestionRaised, Body: `{"agent":"builder-DEV-28","ticket":"DEV-28","message":25,"answer":"had no answer from the architect in 5m0s"}`},
	} {
		e.RunID, e.Subject = f.run.ID, "DEV-28"
		if _, err := f.st.AppendEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	steps, err := f.b.TicketTimeline(ctx, api.Latest, "DEV-28")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		title, detail string
		actor         api.Actor
	}{
		{"Asked the architect", "Which table holds invoices?", api.Actor{Kind: api.ActorAgent, Role: hub.RoleBuilder, Name: "builder-DEV-28"}},
		{"The architect answered", "The invoices table.", api.Actor{Kind: api.ActorAgent, Role: hub.RoleArchitect, Name: hub.RoleArchitect}},
		{"Passed to a person", "decision 3", api.Actor{Kind: api.ActorAgent, Role: hub.RoleArchitect, Name: hub.RoleArchitect}},
		{"Raised to a person", "had no answer from the architect in 5m0s", afmActor},
	}
	var got []api.TimelineStep
	for _, s := range steps {
		if s.Kind == "build" {
			got = append(got, s)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("build steps = %+v, want %d question steps", got, len(want))
	}
	for i, w := range want {
		if got[i].Title != w.title || !strings.Contains(got[i].Detail, w.detail) || got[i].Actor != w.actor {
			t.Errorf("step %d = %+v, want %q with %q by %+v", i, got[i], w.title, w.detail, w.actor)
		}
	}
}
