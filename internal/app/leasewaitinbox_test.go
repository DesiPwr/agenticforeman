package app

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A ticket whose builder waits for a lease another ticket holds is in the
// inbox, and the status, saying which and who holds it; one
// building with nothing to wait for is in neither.
func TestBackendInboxSaysWhichLeaseATicketWaitsFor(t *testing.T) {
	t.Parallel()
	f := newBackendFixture(t)
	ctx := context.Background()
	why := "waits for db.migrations, held by XY-4065"
	tickets := []store.Ticket{
		{RunID: f.run.ID, Key: "XY-4068", State: scheduler.StateBuilding, Waits: why},
		{RunID: f.run.ID, Key: "XY-4070", State: scheduler.StateBuilding},
	}
	for _, tk := range tickets {
		if err := f.st.SaveTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	items, err := f.b.Inbox(ctx, api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	want := []api.InboxItem{{Kind: api.InboxLease, Subject: "XY-4068", RunID: f.run.ID, Ticket: "XY-4068", Reason: why, Text: why}}
	if !reflect.DeepEqual(items, want) {
		t.Errorf("inbox =\n%+v\nwant\n%+v", items, want)
	}
	if out := scheduler.FormatStatus(f.run, tickets, time.Now()); !strings.Contains(out, "XY-4068  "+why) {
		t.Errorf("status =\n%s\nwant it to say %q", out, why)
	}
}
