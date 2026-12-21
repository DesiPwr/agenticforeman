package app

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// heldWaitingOnClaim records a ticket as an older afm left it: its builder
// claimed a surface, afm stalled it for a turn with no report, and the
// architect granted the claim after.
func heldWaitingOnClaim(t *testing.T, f *backendFixture, key string, grant bool) {
	t.Helper()
	ctx := context.Background()
	if err := f.st.SaveSurface(ctx, store.Surface{RunID: f.run.ID, Name: "app.commands", Paths: []string{"internal/app/"}}); err != nil {
		t.Fatal(err)
	}
	l, err := f.st.RequestLease(ctx, store.Lease{RunID: f.run.ID, Surface: "app.commands", TicketKey: key, Reason: "resolve the merge"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: key, State: scheduler.StateStalled, Branch: "afm/xy-4061", PR: 1794}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SaveSession(ctx, store.Session{ID: "sess-" + key, RunID: f.run.ID, TicketKey: key, Role: "builder"}); err != nil {
		t.Fatal(err)
	}
	body := `{"reason":"merging origin/main left conflicts the builder did not resolve in a.go: builder ended with no afm-report block","pr":1794}`
	if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStalled, Subject: key, Body: body}); err != nil {
		t.Fatal(err)
	}
	if grant {
		if err := f.st.SetLeaseState(ctx, f.run.ID, l.ID, store.LeaseGranted, "extended for the merge"); err != nil {
			t.Fatal(err)
		}
	}
}

// On server start, a ticket held for a turn with no report whose claim was
// granted since is resumed once with the grant; one whose claim is still
// open stays held.
func TestServerStartResumesATicketHeldBeforeItsAnswerCame(t *testing.T) {
	t.Parallel()
	f, q := resumeFixture(t)
	heldWaitingOnClaim(t, f, "XY-4061", true)
	heldWaitingOnClaim(t, f, "XY-4062", false)
	ctx := context.Background()

	f.b.resumeAnsweredHolds(ctx)

	got, err := f.st.GetTicket(ctx, f.run.ID, "XY-4061")
	if err != nil || got.State != scheduler.StateResumed {
		t.Fatalf("XY-4061 = %+v, %v; want resumed", got, err)
	}
	r, err := f.st.TakeResume(ctx, f.run.ID, "XY-4061")
	if err != nil {
		t.Fatal(err)
	}
	if r.By != "afm" || r.Session != "sess-XY-4061" || !strings.Contains(r.Note, "granted") || !strings.Contains(r.Note, "extended for the merge") {
		t.Errorf("resume = %+v, want afm resuming its session with the grant", r)
	}
	if other, _ := f.st.GetTicket(ctx, f.run.ID, "XY-4062"); other.State != scheduler.StateStalled {
		t.Errorf("XY-4062 = %s, want still stalled: its claim has no answer", other.State)
	}
	if len(q.moves) != 1 {
		t.Errorf("tracker moves = %v, want only XY-4061 back to ready", q.moves)
	}

	// A second start does nothing more: the ticket is no longer held.
	f.b.resumeAnsweredHolds(ctx)
	if len(q.moves) != 1 {
		t.Errorf("tracker moves after a second start = %v, want one", q.moves)
	}
}
