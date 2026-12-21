package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A person dismisses a held item with a reason: it leaves the inbox and
// the ticket's timeline says who dismissed it and why. A ticket not held,
// an unknown item and one dismissed already are refused.
func TestDismissingAHeldItemTakesItOutOfTheInbox(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-32", State: scheduler.StateHeld}); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("%d:DEV-32", f.run.ID)
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil || !slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Kind == "held" && it.ID == id }) {
		t.Fatalf("inbox = %+v, %v; want DEV-32 held, by id %s", items, err, id)
	}
	res, err := f.b.DismissInbox(ctx, id, api.DismissOptions{Reason: "built by hand", By: "ana"})
	if err != nil || res.Ticket != "DEV-32" || res.RunID != f.run.ID || res.By != "ana" {
		t.Fatalf("DismissInbox = %+v, %v; want DEV-32 dismissed by ana", res, err)
	}
	items, _ = f.b.Inbox(ctx, api.Latest)
	if slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Ticket == "DEV-32" }) {
		t.Errorf("inbox after dismissing = %+v, want DEV-32 gone", items)
	}
	steps, _ := f.b.TicketTimeline(ctx, api.Latest, "DEV-32")
	if !slices.ContainsFunc(steps, func(s api.TimelineStep) bool {
		return s.Title == "Dismissed from the inbox" && strings.Contains(s.Detail, "built by hand") && s.Actor.Name == "ana"
	}) {
		t.Errorf("timeline = %+v, want ana's dismissal and why", steps)
	}
	for _, tc := range []struct {
		id   string
		want error
	}{
		{id, api.ErrConflict},
		{fmt.Sprintf("%d:DEV-28", f.run.ID), api.ErrConflict},
		{fmt.Sprintf("%d:DEV-99", f.run.ID), api.ErrNotFound},
		{"DEV-32", api.ErrInvalid},
	} {
		if _, err := f.b.DismissInbox(ctx, tc.id, api.DismissOptions{Reason: "x", By: "ana"}); !errors.Is(err, tc.want) {
			t.Errorf("DismissInbox(%s) = %v, want %v", tc.id, err, tc.want)
		}
	}
}

// Planning a ticket again supersedes its held entries in earlier runs.
func TestPlanningATicketAgainSupersedesItsHeldEntries(t *testing.T) {
	t.Parallel()
	st, _ := openAppStore(t)
	ctx := context.Background()
	old, err := st.CreateRun(ctx, store.Run{Epic: "Billing", StartedBy: "n", State: store.RunFinished, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTicket(ctx, store.Ticket{RunID: old.ID, Key: "T-1", State: scheduler.StateStalled}); err != nil {
		t.Fatal(err)
	}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "T-1", Project: "Billing"}}}}
	r, _, err := makePlan(ctx, st, planOpts(t, t.TempDir()), planNames{}, tr, &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces")}}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	cleared, err := st.HeldCleared(ctx, old.ID)
	if c := cleared["T-1"]; err != nil || c.Kind != store.ClearSuperseded || !strings.Contains(c.Reason, fmt.Sprintf("planned again in run %d", r.ID)) {
		t.Errorf("T-1's clear in run %d = %+v, %v; want superseded by run %d's plan", old.ID, cleared, err, r.ID)
	}
	evs, err := st.ListSubjectEvents(ctx, old.ID, "T-1", EventHeldSuperseded)
	if err != nil || len(evs) != 1 {
		t.Errorf("superseded events = %+v, %v; want one", evs, err)
	}
}
