package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
)

// QA is named the way the reviewer is, and by the name its recorded output
// already went under, so the UI's agent list finds the same agent.
func TestQAForNamesTheTicketsQA(t *testing.T) {
	got := QAFor("DEV-1")
	if want := (Agent{Role: hub.RoleQA, Name: "qa-DEV-1", Ticket: "DEV-1"}); got != want {
		t.Errorf("QAFor = %+v, want %+v", got, want)
	}
	if got.Name != hubless(Agent{Role: hub.RoleQA, Ticket: "DEV-1"}).Name {
		t.Errorf("QAFor's name %q differs from the name QA's output was recorded under", got.Name)
	}
}

// A named QA turn reaches the runtime with its identity, as a reviewer turn
// does, so the runtime gives it a hub, hooks and tools; its events and
// usage go under its name and ticket.
func TestDriverGivesQAItsHubLikeTheReviewer(t *testing.T) {
	f := newFixture(t)
	rt := &fakeRuntime{caps: All(), tokens: Tokens{Input: 3, Output: 5}, turns: []func(Request){
		func(Request) {},
		func(req Request) {
			req.OnEvent(Event{Kind: EventSession, SessionID: "sess-1"})
			req.OnEvent(Event{Kind: EventText, Text: "checked"})
		},
	}}
	d := f.driver(t, rt, HubTools)
	ctx := context.Background()
	if _, err := d.Start(ctx, Request{Agent: ReviewerFor("DEV-1"), Prompt: "review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(ctx, Request{Agent: QAFor("DEV-1"), Prompt: "check"}); err != nil {
		t.Fatal(err)
	}
	rev, qa := rt.starts[0], rt.starts[1]
	if rev.Agent == (Agent{}) || qa.Agent != QAFor("DEV-1") {
		t.Fatalf("runtime got reviewer %+v and QA %+v; want both with their identity, so both get a hub", rev.Agent, qa.Agent)
	}
	ev, err := f.st.ListEvents(ctx, f.run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var text bool
	for _, e := range ev {
		if e.Kind == "agent_text" {
			text = e.Subject == "qa-DEV-1" && strings.Contains(e.Body, `"ticket":"DEV-1"`)
		}
	}
	if !text {
		t.Errorf("events %+v, want QA's text under qa-DEV-1 on DEV-1", ev)
	}
	totals, err := f.st.UsageTotals(ctx, f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, u := range totals {
		found = found || (u.Role == hub.RoleQA && u.Ticket == "DEV-1" && u.Turns == 1)
	}
	if !found {
		t.Errorf("usage totals %+v, want QA's one turn on DEV-1", totals)
	}
}
