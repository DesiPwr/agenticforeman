package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// resumedElsewhere is a run with DEV-28 held in it with its draft #8,
// while a newer running run of the same repo had listed it resumed by
// taking this run's decision for it, and never built it. It returns that
// run.
func resumedElsewhere(t *testing.T, h *hookFixture) store.Run {
	t.Helper()
	ctx := context.Background()
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateHeld, Waits: "waits on a person", Branch: "afm/dev-28", PR: 8})
	other, err := h.st.CreateRun(ctx, store.Run{Epic: h.run.Epic, StartedBy: "n", State: store.RunRunning, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.SaveTicket(ctx, store.Ticket{RunID: other.ID, Key: "DEV-28", State: scheduler.StateResumed,
		Waits: scheduler.WaitResumeApplied}); err != nil {
		t.Fatal(err)
	}
	h.b.cfg.Queue = func() (ticketQueue, error) { return &fakeQueue{}, nil }
	return other
}

// builtAgain is what the run's resumed build of DEV-28 does once its
// builder pushed: it saves the ticket in review on its pull request and
// leaves the runs that had it only resumed (the scheduler's publish), and
// CI passes on the head.
func builtAgain(t *testing.T, h *hookFixture) {
	t.Helper()
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	if _, err := h.st.LeaveResumedElsewhere(context.Background(), h.run.ID, "DEV-28"); err != nil {
		t.Fatal(err)
	}
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8"}`)
}

// A held ticket resumed while another run had it resumed reaches review,
// and takes its place in the merge line: its green draft is marked ready,
// and status, the inbox and the merge line all have it in review, none as
// resumed.
func TestAResumedTicketThatReachesReviewRejoinsTheMergeLine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := lineFixture(t, pack.MergeInOrder, nil)
	other := resumedElsewhere(t, h)
	if _, err := h.b.Resume(ctx, api.RunRef(h.run.ID), "DEV-28", api.ResumeOptions{By: "ana", Confirm: true}); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	builtAgain(t, h)
	h.poll(t)

	if got := readiedOf(h.backendFixture); !slices.Contains(got, 8) {
		t.Errorf("marked ready %v, want DEV-28's green draft #8", got)
	}
	wantStatusInReview(t, h, other)
	wantNoneResumed(t, h)
}

// wantStatusInReview checks status has DEV-28 in review in h's run, and
// not at all in other, the run that had it resumed.
func wantStatusInReview(t *testing.T, h *hookFixture, other store.Run) {
	t.Helper()
	ctx := context.Background()
	st, err := h.b.RunStatus(ctx, api.RunRef(h.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(st.Tickets, func(tk api.Ticket) bool { return tk.Key == "DEV-28" }); i < 0 || st.Tickets[i].State != scheduler.StateReview {
		t.Errorf("status of run %d = %+v, want DEV-28 in review", h.run.ID, st.Tickets)
	}
	otherSt, err := h.b.RunStatus(ctx, api.RunRef(other.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(otherSt.Text, "DEV-28") {
		t.Errorf("status of run %d still has DEV-28:\n%s", other.ID, otherSt.Text)
	}
}

// wantNoneResumed checks the merge line, the inbox and needs-me have
// DEV-28 moving toward merge, none counting it as resumed.
func wantNoneResumed(t *testing.T, h *hookFixture) {
	t.Helper()
	m, err := h.b.EpicMerges(context.Background(), fixtureEpic)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lineOf(m) {
		if strings.HasPrefix(l, "DEV-28: ") && (strings.Contains(l, "stepped out") || strings.Contains(l, "resumed")) {
			t.Errorf("merge line has %q, want DEV-28 moving in it", l)
		}
	}
	for k, why := range reasons(t, h.backendFixture) {
		if strings.Contains(why, "resumed") {
			t.Errorf("inbox says %s: %q, want nobody counted as resumed", k, why)
		}
	}
	if need := epicNeeds(t, h.backendFixture); slices.ContainsFunc(need.Items, func(n api.NeedItem) bool {
		return n.PR == 8 && n.Kind == api.NeedHeld
	}) {
		t.Errorf("needs me = %+v, want #8 not held for a person", need)
	}
}

// An older store can still have a ticket resumed in a newer run while
// its pull request waits in review in an older one. The green draft afm
// then does not mark ready says why in words a person can act on, naming
// the run that holds the ticket, and the log line, the inbox and
// needs-me give the same reason.
func TestAGreenDraftHeldBackByAResumedRowElsewhereNamesThatRun(t *testing.T) {
	t.Parallel()
	h := lineFixture(t, pack.MergeInOrder, nil)
	other := resumedElsewhere(t, h)
	setTicket(t, h, store.Ticket{Key: "DEV-28", State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8})
	h.event(t, scheduler.EventCIPassed, "DEV-28", `{"pr":8,"head":"sha8"}`)
	var logged lockedLog
	h.b.cfg.Log = slog.New(slog.NewTextHandler(&logged, nil))
	now := time.Now().Add(draftGreenLimit + time.Minute)
	h.b.cfg.Now = func() time.Time { return now }

	items := dev28Items(t, h.backendFixture)
	want := fmt.Sprintf("afm counts DEV-28 in run %d, where it is resumed: starts when the run next reads the tracker, "+
		"not in run %d, whose pull request #8 this is", other.ID, h.run.ID)
	if len(items) != 1 || items[0].Kind != "stuck" || !strings.Contains(items[0].Text, want) {
		t.Fatalf("items = %+v, want one stuck item saying %q", items, want)
	}
	if strings.Contains(items[0].Text, "resumed: resumed") {
		t.Errorf("item says the state twice: %q", items[0].Text)
	}
	if line := logged.String(); !strings.Contains(line, "a green draft afm has not marked ready") || !strings.Contains(line, want) {
		t.Errorf("log = %s, want the stuck line with reason %q", line, want)
	}
	if need := epicNeeds(t, h.backendFixture); !slices.ContainsFunc(need.Items, func(n api.NeedItem) bool {
		return n.PR == 8 && strings.Contains(n.Text, want)
	}) {
		t.Errorf("needs me = %+v, want #8 saying %q", need, want)
	}
}
