package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// planHeldOnQuestion plans BILL-12 and BILL-13 where the architect's
// replies classifying BILL-13 cannot be used twice, so planning holds it
// and asks a person. It returns the backend and the run's ID.
func planHeldOnQuestion(t *testing.T) (*backend, int64) {
	t.Helper()
	ctx := context.Background()
	st, path := openAppStore(t)
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "Invoice API"}, {Key: "BILL-13", Title: "Totals"}}}}
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), "not json", "still not json"}}
	var out bytes.Buffer
	r, p, err := makePlan(ctx, st, planOpts(t, t.TempDir()), planNames{}, tr, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if _, held := p.Held("BILL-13"); !held {
		t.Fatalf("BILL-13 is not held: %+v", p)
	}
	return newBackend(st, backendConfig{StorePath: path}), r.ID
}

// The architect's question on a ticket was once filed as an event nothing
// showed, so nobody could answer it. Now it is a decision: in the inbox
// and on Home, naming the ticket and question.
func TestAPlanningQuestionReachesTheInboxAndTheEpicsNeeds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b, runID := planHeldOnQuestion(t)

	items, err := b.Inbox(ctx, api.RunRef(runID))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool {
		return it.Kind == "decision" && strings.Contains(it.Text, "BILL-13")
	})
	if i < 0 {
		t.Fatalf("the inbox has no decision naming BILL-13: %+v", items)
	}
	if !strings.Contains(items[i].Text, "How does BILL-13 relate") {
		t.Errorf("inbox item = %+v, want the architect's question", items[i])
	}

	h, err := b.Home(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := homeCard(t, h, "Billing")
	j := slices.IndexFunc(e.NeedsMe.Items, func(n api.NeedItem) bool {
		return n.Kind == api.NeedQuestion && strings.Contains(n.Text, "BILL-13") && n.Run == runID
	})
	// A followed epic's page lists Home's needs-me, both from epicQuestions
	// (TestHomeListsAFollowedEpicsQuestionsAndDrafts).
	if j < 0 {
		t.Errorf("Home's needs-me for Billing = %+v, want the question on BILL-13", e.NeedsMe.Items)
	}
}

// holdInPlan saves the fixture's plan with key held for a person, and key
// held in its run with state.
func holdInPlan(t *testing.T, f *backendFixture, key, state string) {
	t.Helper()
	ctx := context.Background()
	p := plan.Derive(nil, []plan.Ticket{{Key: "DEV-28", Produces: []string{"api"}}, {Key: "DEV-31", Consumes: []string{"api"}}}, nil)
	p.Hold(key, "the architect could not classify it, so a person was asked")
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SavePlan(ctx, f.run.ID, string(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ApprovePlan(ctx, f.run.ID, "naresh"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: key, State: state}); err != nil {
		t.Fatal(err)
	}
}

// afm resume --replan on a ticket the plan holds for a person, or one
// dropped while held, asks the running run to have the architect place it
// again, with no person answering and no confirmation of what it waits
// for.
func TestResumeReplanAsksTheRunToPlaceAHeldTicketAgain(t *testing.T) {
	t.Parallel()
	for name, state := range map[string]string{"held": scheduler.StateHeld, "dropped": scheduler.StateDropped} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newBackendFixture(t)
			holdInPlan(t, f, "DEV-40", state)
			res, err := f.b.Resume(ctx, api.RunRef(f.run.ID), "DEV-40", api.ResumeOptions{By: "naresh", Note: "it only reads the api", Replan: true})
			if err != nil {
				t.Fatalf("Resume: %v", err)
			}
			if !strings.Contains(res.Placed, "places it in run") {
				t.Errorf("result = %+v, want it to say the architect places it again", res)
			}
			evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-40", scheduler.EventReplanAsked)
			if err != nil || len(evs) != 1 {
				t.Fatalf("replan events = %+v, %v; want one", evs, err)
			}
			var got scheduler.ReplanAsked
			if err := json.Unmarshal([]byte(evs[0].Body), &got); err != nil || got.By != "naresh" || got.Note != "it only reads the api" {
				t.Errorf("replan asked = %+v, %v", got, err)
			}
		})
	}
}
