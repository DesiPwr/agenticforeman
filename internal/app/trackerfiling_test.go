package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func decisionItem(t *testing.T, items []api.InboxItem, id int64) api.InboxItem {
	t.Helper()
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.Kind == "decision" && it.Decision == id })
	if i < 0 {
		t.Fatalf("inbox = %+v, want decision %d", items, id)
	}
	return items[i]
}

// The inbox says when a decision's question could not be filed, and when
// one was kept though it reads back otherwise.
func TestInboxSaysHowFilingADecisionWent(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	failed := fileRun44(t, f.st, f.run.ID)
	for range 3 {
		if err := f.st.FailPersonDecisionFiling(ctx, failed.ID, "jira is down", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	kept := fileRun44(t, f.st, f.run.ID)
	if err := f.st.SetPersonDecisionTicket(ctx, kept.ID, "XY-4538", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.st.NotePersonDecisionTracker(ctx, kept.ID, "reads back with another title"); err != nil {
		t.Fatal(err)
	}
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if text := decisionItem(t, items, failed.ID).Text; !strings.Contains(text, "filing its question in the tracker failed 3 times") ||
		!strings.Contains(text, "jira is down") {
		t.Errorf("failed decision's text = %q, want the failed filing and its error", text)
	}
	if text := decisionItem(t, items, kept.ID).Text; !strings.Contains(text, "XY-4538") || !strings.Contains(text, "reads back with another title") {
		t.Errorf("kept decision's text = %q, want its ticket and the read-back note", text)
	}
	d, err := f.b.Decision(ctx, failed.ID)
	if err != nil || d.TrackerAttempts != 3 || d.TrackerError != "jira is down" {
		t.Errorf("Decision = %+v, %v; want the failed tries and error in the API", d, err)
	}
}

// A run stopped at the hourly cap shows in the inbox until a person
// dismisses it, which lets the run file again.
func TestInboxShowsAStoppedFilingUntilAPersonClearsIt(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventTrackerFilingStopped, Subject: scheduler.TrackerFilingSubject}); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("%d:%s", f.run.ID, scheduler.TrackerFilingSubject)
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(items, func(it api.InboxItem) bool { return it.ID == id })
	if i < 0 || items[i].Kind != "tracker" || !strings.Contains(items[i].Text, "stopped filing") {
		t.Fatalf("inbox = %+v, want the stopped filing, by id %s", items, id)
	}
	res, err := f.b.DismissInbox(ctx, id, api.DismissOptions{Reason: "checked the tickets", By: "naresh"})
	if err != nil || res.RunID != f.run.ID || res.By != "naresh" {
		t.Fatalf("DismissInbox = %+v, %v", res, err)
	}
	items, _ = f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.ID == id }) {
		t.Errorf("inbox after clearing = %+v, want the stopped filing gone", items)
	}
	evs, _ := f.st.ListKindEvents(ctx, f.run.ID, scheduler.TrackerFilingKinds...)
	if st := scheduler.TrackerFilingState(evs, time.Now()); st.Stopped {
		t.Errorf("filing state after clearing = %+v, want it to file again", st)
	}
	if _, err := f.b.DismissInbox(ctx, id, api.DismissOptions{Reason: "again", By: "naresh"}); err == nil {
		t.Error("clearing a filing that is not stopped succeeded, want a conflict")
	}
}
