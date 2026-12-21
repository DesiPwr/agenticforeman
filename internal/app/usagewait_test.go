package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// usageFigure is the figure the refusal in seedUsageWait gave.
const usageFigure = "plan usage 80% is at or over 80%"

// seedUsageWait leaves DEV-50 in the fixture's running run waiting on plan
// usage, as the scheduler saves a ticket whose review gate was refused for
// it. The server's own usage reading, 38%, is under the run's limit.
func seedUsageWait(t *testing.T, f *backendFixture) {
	t.Helper()
	cause := fmt.Errorf("review after merging origin/master: review gate: review DEV-50: QA: %s: %w", usageFigure, runtime.ErrUsageCap)
	tk := store.Ticket{RunID: f.run.ID, Key: "DEV-50", State: scheduler.StateQueued, Waits: scheduler.UsageWaitText(cause), Branch: "afm/dev-50", PR: 12}
	if err := f.st.SaveTicket(context.Background(), tk); err != nil {
		t.Fatal(err)
	}
}

// On the Work board a ticket refused for plan usage waits on usage, with
// the figure, not on a person.
func TestWorkShowsATicketWaitingOnPlanUsage(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedUsageWait(t, f)
	w, err := f.b.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := workTicket(t, w, "DEV-50")
	if got.Waits != api.WaitUsage || !strings.Contains(got.Why, usageFigure) {
		t.Errorf("DEV-50 waits %q why %q, want %q naming %q", got.Waits, got.Why, api.WaitUsage, usageFigure)
	}
}

// Home names the ticket waiting on plan usage with the figure, and lists
// nothing for a person to do about it.
func TestHomeShowsATicketWaitingOnPlanUsageNotAsAHold(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedUsageWait(t, f)
	h, err := f.b.Home(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var epic *api.HomeEpic
	for i := range h.Epics {
		if h.Epics[i].Epic == f.run.Epic {
			epic = &h.Epics[i]
		}
	}
	if epic == nil {
		t.Fatalf("no card for %q on Home: %+v", f.run.Epic, h.Epics)
	}
	for _, it := range epic.NeedsMe.Items {
		if it.Ticket == "DEV-50" || strings.Contains(it.Text, "DEV-50") {
			t.Errorf("needs me lists DEV-50 (%+v), want nothing for a person", it)
		}
	}
	act := epic.Activity.Now.Text + " " + epic.Activity.Next.Text
	if !strings.Contains(act, "DEV-50") || !strings.Contains(act, scheduler.WaitPlanUsage) || !strings.Contains(act, usageFigure) {
		t.Errorf("activity %q does not say DEV-50 waits on plan usage with the figure", act)
	}
}

// The inbox says the run waits on plan usage, naming the ticket and the
// figure, even though the server's own reading is under the limit; it
// offers nothing to do and lists no hold for the ticket.
func TestInboxSaysTheRunWaitsOnPlanUsage(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	seedUsageWait(t, f)
	ctx := context.Background()
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var usage []api.InboxItem
	for _, it := range items {
		switch {
		case it.Kind == api.InboxUsageLimit:
			usage = append(usage, it)
		case it.Ticket == "DEV-50":
			t.Errorf("inbox has a %s item for DEV-50, want only its run's plan usage wait", it.Kind)
		}
	}
	if len(usage) != 1 {
		t.Fatalf("usage items = %+v, want one for the run", usage)
	}
	it := usage[0]
	if it.RunID != f.run.ID || !strings.Contains(it.Text, "waits on plan usage") || !strings.Contains(it.Text, "DEV-50") ||
		!strings.Contains(it.Text, usageFigure) {
		t.Errorf("usage item = %+v, want run %d waiting on plan usage for DEV-50 with %q", it, f.run.ID, usageFigure)
	}
	feed, err := f.b.Feed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fi := range feed.Items {
		if fi.Kind != api.InboxUsageLimit {
			continue
		}
		found = true
		if !strings.Contains(fi.Title, "waits on plan usage") || !strings.Contains(fi.Title, "DEV-50") || len(fi.Options) != 0 {
			t.Errorf("feed item %+v, want a title saying the run waits on plan usage for DEV-50, with nothing to do", fi)
		}
	}
	if !found {
		t.Error("the feed has no usage_limit item")
	}
}

// The inbox names the machine whose plan usage holds each ticket.
// The server's own reading, 38%, is the conductor's, so the run's limit of
// 30% holds only what would start on the conductor, and it says so; a
// ticket waiting for the worker it is pinned to, over the limit, names
// that worker and its figure.
func TestInboxNamesTheMachineWhoseUsageHoldsATicket(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	if err := f.st.SetRunLimits(ctx, f.run.ID, 0.3, 0.9); err != nil {
		t.Fatal(err)
	}
	waits := scheduler.WaitPinned + " naresh-1: its plan usage 86% is at or over 80%"
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-60", State: scheduler.StateQueued, Waits: waits}); err != nil {
		t.Fatal(err)
	}
	waitForReading(t, f)
	items, err := f.b.Inbox(ctx, api.Latest)
	if err != nil {
		t.Fatal(err)
	}
	var it *api.InboxItem
	for i := range items {
		if items[i].Kind == api.InboxUsageLimit {
			it = &items[i]
		}
	}
	if it == nil {
		t.Fatalf("no usage item in %+v", items)
	}
	for _, want := range []string{"starts no new ticket on the conductor", "the conductor's plan usage is 38%", "DEV-60 (naresh-1's plan usage 86% is at or over 80%)"} {
		if !strings.Contains(it.Text, want) {
			t.Errorf("usage item text %q; want it to say %q", it.Text, want)
		}
	}
}

func waitForReading(t *testing.T, f *backendFixture) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); f.b.planUsage.Reading().At.IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the plan usage was never read")
		}
	}
}
