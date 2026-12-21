package runtime

import (
	"context"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestDriverRecordsEachSessionWithItsEventsAndTurns(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	rt := &fakeRuntime{caps: All(), tokens: Tokens{Input: 3, CostUSD: 0.5}, turns: []func(Request){func(req Request) {
		req.OnEvent(Event{Kind: EventSession, SessionID: "sess-1"})
		req.OnEvent(Event{Kind: EventText, Text: "looking"})
		req.OnEvent(Event{Kind: EventTurnEnd, SessionID: "sess-1", Text: "done"})
	}}}
	d := f.driver(t, rt, HubTools)
	if _, err := d.Start(ctx, Request{Agent: builder, Prompt: "build it"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Session != "sess-1" {
			t.Errorf("event %s has session %q, want sess-1", e.Kind, e.Session)
		}
	}
	got, err := f.st.TicketSessions(ctx, f.run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "sess-1" || got[0].Role != "builder" || got[0].Runtime != "fake" {
		t.Fatalf("sessions = %+v; want the builder's sess-1 on the fake runtime", got)
	}
	if got[0].Turns != 1 || got[0].Tokens.Input != 3 {
		t.Fatalf("session turns %d, tokens %+v; want the turn counted", got[0].Turns, got[0].Tokens)
	}
}

func TestDriverTagsAResumedTurnsEventsBeforeTheRuntimeNamesIt(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	rt := &fakeRuntime{caps: All(), turns: []func(Request){func(req Request) {
		req.OnEvent(Event{Kind: EventText, Text: "back again"})
	}}}
	d := f.driver(t, rt, HubTools)
	if _, err := d.Resume(ctx, Request{Agent: builder, SessionID: "sess-0", Prompt: "fix it"}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	evs, err := f.st.SessionEvents(ctx, "sess-0", 0, 10, "agent_text")
	if err != nil || len(evs) != 1 {
		t.Fatalf("sess-0's text = %+v, %v; want the resumed turn's", evs, err)
	}
}

func TestDriverRecordsTheSessionOfAnAgentWithoutAHub(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := f.driver(t, &fakeRuntime{caps: All()}, HubTools)
	reviewer := Agent{Role: "reviewer", Ticket: "DEV-1"}
	if _, err := d.Start(ctx, Request{Owner: reviewer, Agent: reviewer, Prompt: "review it"}); err != nil {
		t.Fatal(err)
	}
	got, err := f.st.TicketSessions(ctx, f.run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Role != "reviewer" || got[0].ID != "sess-1" {
		t.Fatalf("sessions = %+v; want the reviewer's", got)
	}
	// Still no events: an agent with no hub has none.
	if evs, _ := f.st.ListEvents(ctx, f.run.ID, 0); len(evs) != 0 {
		t.Fatalf("events = %+v, want none", evs)
	}
}

// TestDriverRecordsTheOutputOfAnAgentWithoutAHub: QA and the reviewer have no
// hub, but what they say and run is recorded under a name made from their
// role and ticket, so the UI can show it. On 28 Nov 2026 the UI showed "No
// output recorded" for every QA and reviewer session.
func TestDriverRecordsTheOutputOfAnAgentWithoutAHub(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	rt := &fakeRuntime{caps: All(), turns: []func(Request){func(r Request) {
		r.OnEvent(Event{Kind: EventSession, SessionID: "sess-1"})
		r.OnEvent(Event{Kind: EventText, Text: "every criterion holds"})
	}}}
	d := f.driver(t, rt, HubTools)
	qa := Agent{Role: "qa", Ticket: "DEV-1"}
	if _, err := d.Start(ctx, Request{Agent: qa, Prompt: "check it"}); err != nil {
		t.Fatal(err)
	}
	if got := rt.starts[0].Agent; got != (Agent{}) {
		t.Errorf("runtime saw agent %+v, want none, so the turn still has no hub", got)
	}
	evs, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var texts []store.Event
	for _, e := range evs {
		if e.Kind == "agent_"+EventText {
			texts = append(texts, e)
		}
	}
	if len(texts) != 1 || texts[0].Subject != "qa-DEV-1" || texts[0].Session != "sess-1" {
		t.Fatalf("text events = %+v, want one from qa-DEV-1 in session sess-1", texts)
	}
	sessions, err := f.st.TicketSessions(ctx, f.run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Role != "qa" {
		t.Errorf("sessions = %+v, want the one QA session", sessions)
	}
}
